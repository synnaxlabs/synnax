// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"path"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var codec = json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))

// offsetFS records the offset of each read of the file name.
type offsetFS struct {
	xfs.FS
	name string
	offs *[]int64
}

func (f offsetFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return offsetFile{File: file, offs: f.offs}, nil
}

type offsetFile struct {
	xfs.File
	offs *[]int64
}

func (f offsetFile) ReadAt(p []byte, off int64) (int, error) {
	*f.offs = append(*f.offs, off)
	return f.File.ReadAt(p, off)
}

// unsteadyFS gives each read of the file name other bytes, so no two reads agree.
type unsteadyFS struct {
	xfs.FS
	name string
}

func (f unsteadyFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return &unsteadyFile{File: file}, nil
}

type unsteadyFile struct {
	xfs.File
	reads byte
}

func (f *unsteadyFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.reads++
	for i := range p[:n] {
		p[i] ^= f.reads
	}
	return n, err
}

var errRead = errors.New("read failed")

// failFS fails read number at, from zero, of the file name with errRead, and counts the
// reads of that file in reads. A negative at fails none.
type failFS struct {
	xfs.FS
	name  string
	at    int
	reads *int
}

func (f failFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return failFile{File: file, fs: f}, nil
}

type failFile struct {
	xfs.File
	fs failFS
}

func (f failFile) ReadAt(p []byte, off int64) (int, error) {
	n := *f.fs.reads
	*f.fs.reads++
	if n == f.fs.at {
		return 0, errRead
	}
	return f.File.ReadAt(p, off)
}

// segmentsOf returns the segments of ch, in rising order of identity.
func segmentsOf(ch *state.Channel) []state.Segment {
	var segs []state.Segment
	for seg := range ch.All() {
		segs = append(segs, *seg)
	}
	return segs
}

// pointersOf returns the pointers of segment i of ch.
func pointersOf(ch *state.Channel, i int) []state.Pointer {
	var ps []state.Pointer
	for _, p := range segmentsOf(ch)[i].Pointers.All() {
		ps = append(ps, p)
	}
	return ps
}

// pointers is the bound at which the state seals a segment by default.
const pointers = 4096

// old is a pointer of an old index.domain file.
type old struct {
	start, end   telem.TimeStamp
	file         uint16
	offset, size uint32
}

// oldRoot writes the files of the old layout.
type oldRoot struct{ fs xfs.FS }

func (r oldRoot) write(name string, b []byte) {
	GinkgoHelper()
	sub := MustSucceed(r.fs.Sub(path.Dir(name)))
	f := MustSucceed(sub.Open(path.Base(name), os.O_CREATE|os.O_RDWR|os.O_TRUNC))
	MustSucceed(f.WriteAt(b, 0))
	Expect(f.Close()).To(Succeed())
}

// channel writes the meta.json file of ch, with the name that the old layout kept:
// "idx" for an index, "virtual" for a virtual channel, and "data" otherwise.
func (r oldRoot) channel(ch channel.Channel) {
	GinkgoHelper()
	ch.Version = channel.Version3
	var m map[string]any
	Expect(codec.Decode(MustSucceed(codec.Encode(ch)), &m)).To(Succeed())
	switch {
	case ch.IsIndex:
		m["name"] = "idx"
	case ch.Virtual:
		m["name"] = "virtual"
	default:
		m["name"] = "data"
	}
	r.write(fmt.Sprintf("%d/meta.json", ch.Key), MustSucceed(codec.Encode(m)))
}

func (r oldRoot) pointers(key uint32, ptrs ...old) {
	GinkgoHelper()
	b := make([]byte, 26*len(ptrs))
	for i, p := range ptrs {
		e := b[26*i:]
		binary.LittleEndian.PutUint64(e, uint64(p.start))
		binary.LittleEndian.PutUint64(e[8:], uint64(p.end))
		binary.LittleEndian.PutUint16(e[16:], p.file)
		binary.LittleEndian.PutUint32(e[18:], p.offset)
		binary.LittleEndian.PutUint32(e[22:], p.size)
	}
	r.write(fmt.Sprintf("%d/index.domain", key), b)
}

func (r oldRoot) file(key uint32, n uint16, b []byte) {
	GinkgoHelper()
	r.write(fmt.Sprintf("%d/%d.domain", key, n), b)
}

func stamps(ts ...telem.TimeStamp) []byte {
	return telem.NewSeriesV(ts...).Data
}

// strs returns ss as variable-type samples: a uint32 length, then the bytes.
func strs(ss ...string) []byte {
	var b []byte
	for _, s := range ss {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return b
}

func idx(key uint32) channel.Channel {
	return channel.Channel{
		Key:      key,
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
}

// data returns data key 2 of type dt, timed by index key 1.
func data(dt telem.DataType) channel.Channel {
	return channel.Channel{Key: 2, DataType: dt, Index: 1}
}

func ptr(
	first, last telem.TimeStamp,
	num, pos, offset, length, samples uint32,
) state.Pointer {
	return state.Pointer{
		First:     first,
		Last:      last,
		Alignment: telem.NewAlignment(num, pos),
		Offset:    offset,
		Length:    length,
		Samples:   samples,
	}
}

var _ = Describe("Read", func() {
	var (
		fs   xfs.FS
		root oldRoot
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		root = oldRoot{fs: fs}
	})
	var cfg func() convert.Config
	BeforeEach(func() {
		cfg = func() convert.Config { return convert.Config{FS: fs, Codec: codec, Pointers: pointers} }
	})
	read := func() (*state.Snapshot, []channel.Channel) {
		GinkgoHelper()
		p := MustSucceed(convert.Read(cfg()))
		return p.Snapshot, p.Channels
	}

	It(
		"Should give each index pointer one alignment number, keys rising, then time",
		func() {
			root.channel(idx(20))
			root.file(20, 1, stamps(100, 110, 300, 310))
			root.pointers(20, old{300, 311, 1, 16, 16}, old{100, 111, 1, 0, 16})
			root.channel(idx(10))
			root.file(10, 1, stamps(5, 6, 7))
			root.pointers(10, old{5, 8, 1, 0, 24})
			s, chs := read()
			Expect(chs).To(HaveLen(2))
			Expect(s.Limits).To(Equal(state.Limits{Segments: 3, Alignments: 4}))
			Expect(s.Channels).To(Equal([]*state.Channel{
				state.NewChannel(10, state.Segment{
					ID:       1,
					Clock:    10,
					File:     1,
					DataType: uint8(telem.DataTypeCodeTimestamp),
					Sealed:   true,
					Length:   24,
					Pointers: state.NewPointers(ptr(5, 7, 1, 0, 0, 24, 3)),
				}),
				state.NewChannel(20, state.Segment{
					ID:       2,
					Clock:    20,
					File:     1,
					DataType: uint8(telem.DataTypeCodeTimestamp),
					Sealed:   true,
					Length:   32,
					Pointers: state.NewPointers(
						ptr(100, 110, 2, 0, 0, 16, 2),
						ptr(300, 310, 3, 0, 16, 16, 2),
					),
				}),
			}))
		},
	)

	It(
		"Should take the stamps of an index pointer from its file, not its bounds",
		func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30))
			root.pointers(1, old{5, 1000, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(10, 30, 1, 0, 0, 24, 3)},
			))
		},
	)

	It("Should read the stamps of an old index file in file-offset order", func() {
		root.channel(idx(1))
		root.file(1, 1, stamps(30, 40, 10, 20))
		root.pointers(1, old{30, 41, 1, 0, 16}, old{10, 21, 1, 16, 16})
		var offs []int64
		p := MustSucceed(convert.Read(convert.Config{
			FS:       offsetFS{FS: fs, name: "1/1.domain", offs: &offs},
			Codec:    codec,
			Pointers: pointers,
		}))
		Expect(offs).To(Equal([]int64{0, 0, 8, 8, 16, 16, 24, 24}))
		Expect(pointersOf(p.Snapshot.Channels[0], 0)).To(Equal([]state.Pointer{
			ptr(30, 40, 2, 0, 0, 16, 2),
			ptr(10, 20, 1, 0, 16, 16, 2),
		}))
	})

	It(
		"Should split a data pointer at the start of each index pointer it crosses",
		func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 4, 5))
			root.file(1, 2, stamps(6, 7, 8))
			// The second index pointer starts at the end of the first, as a rollover
			// does.
			root.pointers(1, old{1, 6, 1, 0, 40}, old{6, 9, 2, 0, 24})
			root.channel(data(telem.Float64T))
			root.file(2, 1, telem.NewSeriesV[float64](1, 2, 3, 4, 5, 6, 7, 8).Data)
			root.pointers(2, old{1, 9, 1, 0, 64})
			s, _ := read()
			Expect(segmentsOf(s.Channels[1])).To(Equal([]state.Segment{{
				ID: 3, Clock: 1, File: 1, DataType: uint8(telem.DataTypeCodeFloat64),
				Sealed: true, Length: 64,
				Pointers: state.NewPointers(
					ptr(1, 5, 1, 0, 0, 40, 5),
					ptr(6, 8, 2, 0, 40, 24, 3),
				),
			}}))
		},
	)

	It(
		"Should find the first stamp of a data pointer that starts inside an index pointer",
		func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50, 60))
			root.pointers(1, old{10, 61, 1, 0, 48})
			root.channel(data(telem.Int32T))
			root.file(2, 1, telem.NewSeriesV[int32](3, 4, 5).Data)
			// A rollover starts the pointer between two stamps.
			root.pointers(2, old{21, 51, 1, 0, 12})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(30, 50, 1, 2, 0, 12, 3)},
			))
		},
	)

	It(
		"Should split a variable-type pointer that crosses an index start on whole samples",
		func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.file(1, 2, stamps(4, 5))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 6, 2, 0, 16})
			root.channel(data(telem.StringT))
			b := strs("a", "bcdef", "", "ghi", "jk")
			root.file(2, 1, b)
			root.pointers(2, old{1, 6, 1, 0, uint32(len(b))})
			s, _ := read()
			head := uint32(len(strs("a", "bcdef", "")))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(1, 3, 1, 0, 0, head, 3),
				ptr(4, 5, 2, 0, head, uint32(len(b))-head, 2),
			}))
		},
	)

	It("Should end a variable-type pointer at its end inside an index pointer", func() {
		root.channel(idx(1))
		root.file(1, 1, stamps(1, 2, 3, 4, 5))
		root.pointers(1, old{1, 6, 1, 0, 40})
		root.channel(data(telem.JSONT))
		b := strs(`{"a":1}`, `{"b":2}`)
		root.file(2, 1, b)
		root.pointers(2, old{2, 4, 1, 0, uint32(len(b))})
		s, _ := read()
		Expect(pointersOf(s.Channels[1], 0)).To(Equal(
			[]state.Pointer{ptr(2, 3, 1, 1, 0, uint32(len(b)), 2)},
		))
	})

	It(
		"Should make one segment for each old file, with pointers in file order",
		func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 5, 6))
			root.file(1, 2, stamps(3, 4))
			root.pointers(
				1,
				old{1, 3, 1, 0, 16},
				old{3, 5, 2, 0, 16},
				old{5, 7, 1, 16, 16},
			)
			s, _ := read()
			segs := segmentsOf(s.Channels[0])
			Expect(segs).To(HaveLen(2))
			Expect(segs[0].File).To(BeEquivalentTo(1))
			Expect(segs[0].Length).To(BeEquivalentTo(32))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal([]state.Pointer{
				ptr(1, 2, 1, 0, 0, 16, 2),
				ptr(5, 6, 3, 0, 16, 16, 2),
			}))
			Expect(segs[1].File).To(BeEquivalentTo(2))
			Expect(
				pointersOf(s.Channels[0], 1),
			).To(Equal([]state.Pointer{ptr(3, 4, 2, 0, 0, 16, 2)}))
		},
	)

	It("Should split the pointers of an old file into segments of at most the pointer "+
		"bound, in file order", func() {
		root.channel(idx(1))
		root.file(1, 1, stamps(1, 2, 3))
		root.pointers(1, old{1, 2, 1, 0, 8}, old{2, 3, 1, 8, 8}, old{3, 4, 1, 16, 8})
		c := cfg()
		c.Pointers = 2
		s := MustSucceed(convert.Read(c)).Snapshot
		Expect(s.Channels).To(Equal([]*state.Channel{state.NewChannel(
			1,
			state.Segment{
				ID:       1,
				Clock:    1,
				File:     1,
				DataType: uint8(telem.DataTypeCodeTimestamp),
				Sealed:   true,
				Length:   16,
				Pointers: state.NewPointers(
					ptr(1, 1, 1, 0, 0, 8, 1),
					ptr(2, 2, 2, 0, 8, 8, 1),
				),
			},
			state.Segment{
				ID:       2,
				Clock:    1,
				File:     1,
				DataType: uint8(telem.DataTypeCodeTimestamp),
				Sealed:   true,
				Length:   24,
				Pointers: state.NewPointers(ptr(3, 3, 3, 0, 16, 8, 1)),
			},
		)}))
		Expect(s.Limits).To(Equal(state.Limits{Segments: 3, Alignments: 4}))
	})

	It("Should keep every segment of an old file with more pointers than a log entry "+
		"can replace within the pointer bound", func() {
		const n = 110_000
		root.channel(idx(1))
		ts := make([]telem.TimeStamp, n)
		ptrs := make([]old, n)
		for i := range n {
			ts[i] = telem.TimeStamp(10*i + 1)
			ptrs[i] = old{ts[i], ts[i] + 1, 1, uint32(8 * i), 8}
		}
		root.file(1, 1, stamps(ts...))
		root.pointers(1, ptrs...)
		s, _ := read()
		segs := segmentsOf(s.Channels[0])
		Expect(segs).To(HaveLen((n + pointers - 1) / pointers))
		var (
			count int
			end   uint32
		)
		for _, seg := range segs {
			Expect(seg.Pointers.Len()).To(BeNumerically("<=", pointers))
			Expect(seg.File).To(BeEquivalentTo(1))
			Expect(seg.Pointers.At(0).Offset).To(Equal(end))
			count += seg.Pointers.Len()
			end = seg.Length
		}
		Expect(count).To(Equal(n))
		Expect(end).To(BeEquivalentTo(8 * n))
	})

	Describe("Progress", func() {
		const total = 41
		BeforeEach(func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 24})
			for key := uint32(2); key <= total; key++ {
				ch := data(telem.Int64T)
				ch.Key = key
				root.channel(ch)
				root.file(key, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
				root.pointers(key, old{1, 4, 1, 0, 24})
			}
		})
		counts := func(to int) []int {
			c := make([]int, to+1)
			for i := range c {
				c[i] = i
			}
			return c
		}

		It("Should count each channel once, with no call before the last one "+
			"returned", func() {
			var (
				calls   []int
				busy    atomic.Bool
				overlap atomic.Bool
			)
			c := cfg()
			c.Progress = func(done, all int) error {
				if !busy.CompareAndSwap(false, true) {
					overlap.Store(true)
				}
				defer busy.Store(false)
				time.Sleep(time.Millisecond)
				if all == total {
					calls = append(calls, done)
				}
				return nil
			}
			Expect(MustSucceed(convert.Read(c)).Channels).To(HaveLen(total))
			Expect(overlap.Load()).To(BeFalse())
			Expect(calls).To(Equal(counts(total)))
		})

		It(
			"Should end with the exact error of Progress, and not call it again",
			func() {
				var calls []int
				errStop := errors.New("stop")
				c := cfg()
				c.Progress = func(done, _ int) error {
					if calls = append(calls, done); done == 3 {
						return errStop
					}
					return nil
				}
				p, err := convert.Read(c)
				Expect(p).To(BeNil())
				Expect(err).To(BeIdenticalTo(errStop))
				Expect(calls).To(Equal(counts(3)))
			},
		)

		It("Should count from 0 again without a file that it cannot read", func() {
			var calls []int
			fs = unsteadyFS{FS: fs, name: "1/1.domain"}
			c := cfg()
			c.Progress = func(done, _ int) error {
				calls = append(calls, done)
				return nil
			}
			Expect(MustSucceed(convert.Read(c)).Unread).To(HaveLen(1))
			Expect(calls).To(Equal(append([]int{0}, counts(total)...)))
		})
	})

	DescribeTable("Should refuse a config with no", func(
		edit func(*convert.Config),
		field string,
	) {
		c := cfg()
		edit(&c)
		Expect(convert.Read(c)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(field)),
		))
	},
		Entry("file system", func(c *convert.Config) { c.FS = nil }, "fs"),
		Entry("codec", func(c *convert.Config) { c.Codec = nil }, "codec"),
		Entry("pointer bound", func(c *convert.Config) { c.Pointers = 0 }, "pointers"),
	)

	It(
		"Should skip a virtual channel, and a directory with no meta.json or no key",
		func() {
			root.channel(idx(1))
			root.channel(channel.Channel{
				Key:      3,
				DataType: telem.Float32T,
				Virtual:  true,
			})
			root.write("4/1.domain", []byte{1})
			root.write("5-DELETE-77/meta.json", []byte("{}"))
			root.write("notes/meta.json", []byte("{}"))
			s, chs := read()
			Expect(chs).To(HaveLen(1))
			Expect(chs[0].Key).To(BeEquivalentTo(1))
			Expect(s.Channels).To(BeEmpty())
			Expect(s.Limits).To(Equal(state.Limits{Segments: 1, Alignments: 1}))
		},
	)

	DescribeTable("Should raise the version of an old channel to 3",
		func(version string) {
			root.write("1/meta.json", []byte(`{"key":1,"data_type":"timestamp",`+
				`"IsIndex":true`+version+`}`))
			p := MustSucceed(convert.Read(cfg()))
			Expect(p.Channels).To(HaveExactElements(
				HaveField("Version", channel.Version3),
			))
		},
		Entry("from no version", ""),
		Entry("from version 1", `,"version":1`),
		Entry("from version 2", `,"version":2`),
	)

	It("Should list each channel directory that it skips, with the reason, in rising "+
		"order of key", func() {
		// Key 10 sorts before key 2 in a listing of the root.
		root.channel(channel.Channel{Key: 10, DataType: telem.Int64T, Index: 9})
		root.channel(channel.Channel{Key: 3, DataType: telem.Float32T, Virtual: true})
		root.channel(idx(4))
		root.write("2/1.domain", []byte{1})
		root.write("5/meta.json", []byte("{"))
		root.channel(idx(6))
		fs = unsteadyFS{FS: fs, name: "6/meta.json"}
		p := MustSucceed(convert.Read(cfg()))
		Expect(p.Channels).To(HaveExactElements(HaveField("Key", channel.Key(4))))
		skipped := func(key uint32, cause any) types.GomegaMatcher {
			return SatisfyAll(
				HaveField("Key", key),
				HaveField("Cause", MatchError(cause)),
			)
		}
		Expect(p.Skipped).To(HaveExactElements(
			skipped(2, "no meta.json"),
			skipped(5, ContainSubstring("decode of 5/meta.json")),
			skipped(6, "its meta.json has no two agreeing reads in three"),
			skipped(10, "its index, channel 9, does not convert"),
		))
	})

	It("Should leave out a directory whose name is not the plain form of a key",
		func() {
			root.channel(idx(7))
			root.write("07/1.domain", []byte{1})
			root.write("007/meta.json", []byte("{}"))
			p := MustSucceed(convert.Read(cfg()))
			Expect(p.Channels).To(HaveExactElements(HaveField("Key", channel.Key(7))))
			Expect(p.Skipped).To(BeEmpty())
		})

	It("Should carry the delete intents in rising order", func() {
		p := MustSucceed(convert.Read(convert.Config{
			FS:       fs,
			Codec:    codec,
			Intents:  []uint32{9, 2, 9, 4},
			Pointers: pointers,
		}))
		Expect(p.Snapshot.Intents).To(Equal([]uint32{2, 4, 9}))
	})

	Describe("Cuts", func() {
		var logs *observer.ObservedLogs
		BeforeEach(func() {
			var ins alamos.Instrumentation
			ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
			cfg = func() convert.Config {
				return convert.Config{
					Instrumentation: ins,
					FS:              fs,
					Codec:           codec,
					Pointers:        pointers,
				}
			}
		})
		// warned returns the fields of each warning with the message msg.
		warned := func(msg string) []map[string]any {
			entries := logs.FilterMessage(msg).All()
			fields := make([]map[string]any, 0, len(entries))
			for _, e := range entries {
				fields = append(fields, e.ContextMap())
			}
			return fields
		}
		const (
			pastFile = "cut a pointer that ends past its file to the whole samples " +
				"inside it"
			noStamps = "cut the samples of a data pointer that its index has no " +
				"stamps for"
			noStart = "cut a data pointer whose first stamp is lost, since nothing tells " +
				"which stamps time its samples"
			indexCut = "cut a pointer of an index after its last stamp that rises " +
				"inside its time range"
			below = "emptied a pointer of an index whose first stamp is below its " +
				"time range, which a crash left unwritten, with the data that it times"
			pastEnd = "emptied a pointer of an index whose first stamp is at or past " +
				"the end of its time range, with the data that it times"
			badRecord = "dropped a pointer that a torn index.domain or an old delete " +
				"left wrong"
			trimmed = "cut a pointer that a torn index.domain or an old delete left " +
				"wrong"
			notRising = "cut the samples of an old file whose stamps are below the " +
				"start of the index or at or below a stamp before them"
			moved = "moved a bound of a data pointer that an old delete stored one " +
				"sample off"
			onRepeats = "cut the samples of a data pointer on the last stamp of the " +
				"data pointer before it, which holds that stamp"
		)

		Describe("Old compactions", func() {
			const both = "read a data file that an old compaction did not finish; " +
				"its values can be wrong"

			It("Should read N.domain_temp as file N when N.domain is missing", func() {
				root.channel(idx(1))
				root.write("1/1.domain_temp", stamps(1, 2, 3))
				root.pointers(1, old{1, 4, 1, 0, 24})
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(Equal(
					[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
				))
				Expect(logs.All()).To(BeEmpty())
			})

			It("Should read N.domain at its stored offsets when N.domain_temp is also "+
				"there, warn, and lose only the entry past its end", func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 3))
				root.write("1/1.domain_temp", stamps(9, 9, 9, 9, 9))
				root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 6, 1, 24, 16})
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(ConsistOf(
					SatisfyAll(
						HaveField("First", telem.TimeStamp(1)),
						HaveField("Offset", uint32(0)),
						HaveField("Samples", uint32(3)),
					),
				))
				Expect(warned(both)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("channel", "idx"),
					HaveKeyWithValue("file", "1/1.domain"),
					HaveKeyWithValue("copy", "1/1.domain_temp"),
				)))
				Expect(warned(pastFile)).To(ConsistOf(
					HaveKeyWithValue("file", "1/1.domain"),
				))
			})

			It("Should return the error of a check for N.domain_temp", func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 3))
				root.pointers(1, old{1, 4, 1, 0, 24})
				c := cfg()
				c.FS = existsErrFS{FS: c.FS, err: errExists, on: "1/1.domain_temp"}
				Expect(convert.Read(c)).Error().To(MatchError(errExists))
			})

			It("Should keep entries at their stored offsets in a file that an old "+
				"compaction cut short, and lose only the entry past its end", func() {
				root.channel(idx(1))
				root.file(1, 1, append(make([]byte, 8), stamps(1, 2)...))
				root.pointers(
					1,
					old{1, 2, 1, 8, 8},
					old{2, 3, 1, 16, 8},
					old{3, 4, 1, 24, 8},
				)
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(ConsistOf(
					SatisfyAll(
						HaveField("First", telem.TimeStamp(1)),
						HaveField("Offset", uint32(8)),
						HaveField("Samples", uint32(1)),
					),
					SatisfyAll(
						HaveField("First", telem.TimeStamp(2)),
						HaveField("Offset", uint32(16)),
						HaveField("Samples", uint32(1)),
					),
				))
				Expect(warned(pastFile)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("channel", "idx"),
					HaveKeyWithValue("file", "1/1.domain"),
					HaveKeyWithValue("kept", int64(0)),
				)))
			})

			It("Should read a healthy file with a backfill as stored, with no "+
				"warning", func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(20, 21, 10, 11))
				root.pointers(1, old{10, 12, 1, 16, 16}, old{20, 22, 1, 0, 16})
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(ConsistOf(
					SatisfyAll(
						HaveField("First", telem.TimeStamp(10)),
						HaveField("Offset", uint32(16)),
						HaveField("Samples", uint32(2)),
					),
					SatisfyAll(
						HaveField("First", telem.TimeStamp(20)),
						HaveField("Offset", uint32(0)),
						HaveField("Samples", uint32(2)),
					),
				))
				Expect(logs.All()).To(BeEmpty())
			})
		})

		It("Should cut a pointer that ends past its file to its whole stamps", func() {
			root.channel(idx(1))
			root.file(1, 1, append(stamps(1, 2), 3, 0, 0))
			root.pointers(1, old{1, 4, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(pastFile)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"file":    "1/1.domain",
				"end":     int64(24),
				"length":  int64(19),
				"kept":    int64(16),
			}}))
		})

		It("Should read a data file that an old compaction rewrote after its "+
			"index.domain was stored at its stored offsets, as the old layout does, and "+
			"warn for the pointer that ends past it", func() {
			// The old layout compacts a file by copying the bytes of its pointers back
			// to back, then moves their offsets in memory only. A crash before the next
			// store of index.domain leaves the old offsets over the compacted file, so
			// the old
			// layout reads the values of 70 and 80 for 50 and 60. A file with a delete
			// hole and a tail that a power loss took before a sync has the same lengths
			// and offsets, and there they are right, so the conversion does not guess
			// that the file is packed. Each channel compacts on its own, so here the
			// compaction cut the samples at 30 and 40 from the data file only.
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50, 60, 70, 80))
			root.pointers(1, old{10, 21, 1, 0, 16}, old{50, 61, 1, 32, 16},
				old{70, 81, 1, 48, 16})
			root.channel(data(telem.Uint8T))
			root.file(2, 1, []byte{1, 2, 5, 6, 7, 8})
			root.pointers(2, old{10, 21, 1, 0, 2}, old{50, 61, 1, 4, 2},
				old{70, 81, 1, 6, 2})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(HaveExactElements(
				ptr(10, 20, 1, 0, 0, 2, 2),
				ptr(50, 60, 2, 0, 4, 2, 2),
			))
			Expect(warned(pastFile)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("channel", "data"),
				HaveKeyWithValue("file", "2/1.domain"),
				HaveKeyWithValue("kept", int64(0)),
			)))
		})

		It("Should drop a pointer that names data file 0, and read no file as its "+
			"samples", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(5, 6))
			root.pointers(1, old{1, 4, 0, 0, 24}, old{5, 7, 1, 0, 16})
			s, _ := read()
			Expect(
				segmentsOf(s.Channels[0]),
			).To(ConsistOf(HaveField("File", uint16(1))))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(5, 6, 1, 0, 0, 16, 2)},
			))
			Expect(warned(
				"cut a pointer that names data file 0, which the old layout never wrote",
			)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"offset":  uint32(0),
				"bytes":   uint32(24),
			}}))
		})

		It("Should drop a pointer to a file that does not exist", func() {
			root.channel(idx(1))
			root.pointers(1, old{1, 4, 2, 0, 24})
			s, chs := read()
			Expect(chs).To(HaveLen(1))
			Expect(s.Channels).To(BeEmpty())
			Expect(warned(pastFile)).To(ConsistOf(HaveKeyWithValue("kept", int64(0))))
		})

		It("Should cut a variable-type pointer past its file at a whole sample, and "+
			"time each sample it keeps", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 24})
			root.channel(data(telem.StringT))
			whole := strs("ab", "cde")
			root.file(2, 1, append(slices.Clone(whole), strs("f")[:4]...))
			root.pointers(2, old{1, 4, 1, 0, uint32(len(strs("ab", "cde", "f")))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, uint32(len(whole)), 2)},
			))
			Expect(warned(pastFile)).To(ConsistOf(
				HaveKeyWithValue("kept", int64(len(whole))),
			))
		})

		It("Should cut data samples that have no stamps, and never give them stamps "+
			"past the end of their pointer", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 10, 11))
			root.pointers(1, old{1, 3, 1, 0, 16}, old{10, 12, 1, 16, 16})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4).Data)
			root.pointers(2, old{1, 4, 1, 0, 32})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(segmentsOf(s.Channels[1])[0].Length).To(BeEquivalentTo(16))
			Expect(warned(noStamps)).To(Equal([]map[string]any{{
				"key":     uint32(2),
				"channel": "data",
				"file":    "2/1.domain",
				"offset":  uint32(16),
				"bytes":   uint32(16),
				"index":   uint32(1),
			}}))
		})

		It("Should cut the data samples past the last stamp before the end of their "+
			"pointer, and warn once", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 4, 5))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 6, 1, 24, 16})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data)
			root.pointers(2, old{1, 3, 1, 0, 40})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(24)),
			)))
		})

		It("Should take no stamp at or past the end of a data pointer that holds more "+
			"samples than stamps, where a stamp is lost", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 0, 5))
			root.pointers(1, old{1, 6, 1, 0, 40})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4).Data)
			root.pointers(2, old{1, 3, 1, 0, 32})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(16)),
			)))
		})

		It("Should walk a variable-type pointer that ends past the newest stamp of "+
			"its index, and cut the samples with no stamps", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2))
			root.pointers(1, old{1, 3, 1, 0, 16})
			root.channel(data(telem.StringT))
			b := strs("a", "bc", "def")
			root.file(2, 1, b)
			root.pointers(2, old{1, 4, 1, 0, uint32(len(b))})
			s, _ := read()
			kept := uint32(len(strs("a", "bc")))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, kept, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", kept),
				HaveKeyWithValue("bytes", uint32(len(b))-kept),
			)))
		})

		It("Should cut the bytes of a variable-type pointer that hold no whole "+
			"sample", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 4))
			root.pointers(
				1,
				old{1, 2, 1, 0, 8},
				old{2, 3, 1, 8, 8},
				old{3, 5, 1, 16, 16},
			)
			root.channel(data(telem.StringT))
			b := append(strs("a"), 9, 9)
			root.file(2, 1, b)
			root.pointers(2, old{1, 5, 1, 0, uint32(len(b))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 1, 1, 0, 0, 5, 1)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(5)),
				HaveKeyWithValue("bytes", uint32(2)),
			)))
		})

		It("Should cut the stamps of an index pointer past its file before the data "+
			"it times", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 6, 1, 0, 40})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data)
			root.pointers(2, old{1, 6, 1, 0, 40})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(warned(pastFile)).To(HaveLen(1))
			Expect(
				warned(noStamps),
			).To(ConsistOf(HaveKeyWithValue("offset", uint32(24))))
		})

		It("Should cut a pointer of an index after its last stamp inside its time "+
			"range", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 0, 0))
			root.pointers(1, old{10, 51, 1, 0, 40})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(10, 30, 1, 0, 0, 24, 3)},
			))
			Expect(warned(indexCut)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"file":    "1/1.domain",
				"offset":  uint32(0),
				"stamps":  uint32(5),
				"kept":    uint32(3),
			}}))
		})

		It("Should cut a pointer of an index after its last stamp that rises, when "+
			"its last stamp is inside its range and below its first", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(30, 40, 50, 20))
			root.pointers(1, old{10, 61, 1, 0, 32})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(30, 50, 1, 0, 0, 24, 3)},
			))
			Expect(warned(indexCut)).To(ConsistOf(HaveKeyWithValue("kept", uint32(3))))
		})

		It(
			"Should keep no stamp past the time range of a pointer that it cuts after a "+
				"repeat, so that the stamps of a later pointer stay",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2))
				// A lost block left 100 inside the stamps of file 2, after a repeat of
				// 1.
				root.file(1, 2, stamps(1, 2, 100, 2, 5))
				root.file(1, 3, stamps(11, 12))
				root.pointers(
					1,
					old{1, 3, 1, 0, 16},
					old{3, 10, 2, 0, 40},
					old{10, 20, 3, 0, 16},
				)
				s, _ := read()
				// The root holds three pointers.
				kept := make([]state.Pointer, 0, 3)
				for i := range segmentsOf(s.Channels[0]) {
					kept = append(kept, pointersOf(s.Channels[0], i)...)
				}
				Expect(kept).To(HaveEach(HaveField("Last", BeNumerically("<", 20))))
				Expect(kept).To(ContainElement(SatisfyAll(
					HaveField("First", telem.TimeStamp(11)),
					HaveField("Last", telem.TimeStamp(12)),
				)))
			},
		)

		It(
			"Should take a stamp above the last one of its index pointer as lost, after "+
				"a repeat",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 3, 2, 15, 7))
				root.pointers(1, old{1, 10, 1, 0, 24}, old{5, 20, 1, 24, 24})
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(Equal([]state.Pointer{
					ptr(1, 3, 1, 0, 0, 24, 3),
					ptr(7, 7, 2, 2, 40, 8, 1),
				}))
				Expect(warned(notRising)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("start", telem.TimeStamp(2).String()),
					HaveKeyWithValue("end", telem.TimeStamp(2).String()),
					HaveKeyWithValue("samples", uint32(2)),
				)))
			},
		)

		It("Should empty a pointer of an index whose first stamp is below its range, "+
			"and cut one whose last stamp is outside", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 0, 0, 0, 9))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 1, 24, 24})
			s, _ := read()
			Expect(s.Limits.Alignments).To(BeEquivalentTo(2))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(below)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("channel", "idx"),
				HaveKeyWithValue("offset", uint32(24)),
			)))
			Expect(warned(indexCut)).To(ConsistOf(HaveKeyWithValue("kept", uint32(2))))
		})

		DescribeTable("Should keep no more data samples in the range of a cut index "+
			"pointer than the stamps that it keeps",
			func(stamps []byte, p old, kept uint32, msg string) {
				root.channel(idx(1))
				root.file(1, 1, stamps)
				root.pointers(1, p)
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
				root.pointers(2, old{p.start, p.end, 1, 0, 48})
				s, _ := read()
				samples := func(key uint32) uint32 {
					var n uint32
					for _, ch := range s.Channels {
						if ch.Key != key {
							continue
						}
						for _, seg := range segmentsOf(ch) {
							for _, q := range seg.Pointers.All() {
								n += q.Samples
							}
						}
					}
					return n
				}
				Expect(samples(1)).To(Equal(kept))
				Expect(samples(2)).To(BeNumerically("<=", kept))
				Expect(warned(msg)).To(HaveLen(1))
			},
			Entry("it ends past its file",
				stamps(1, 2, 3), old{1, 7, 1, 0, 48}, uint32(3), pastFile),
			Entry(
				"its stamps stop rising before a tail of zeros",
				stamps(
					10,
					20,
					30,
					0,
					0,
					0,
				),
				old{10, 61, 1, 0, 48},
				uint32(3),
				indexCut,
			),
			Entry(
				"its stamps stop rising before a stamp that is not zero",
				stamps(
					30,
					40,
					50,
					20,
					0,
					0,
				),
				old{10, 61, 1, 0, 48},
				uint32(3),
				indexCut,
			),
			Entry("its first stamp is below its range",
				stamps(0, 0, 0, 0, 0, 0), old{4, 10, 1, 0, 48}, uint32(0), below),
		)

		It("Should keep no more data samples in the range of a cut index pointer than "+
			"the stamps that it keeps, when the data runs on into the next one", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(30, 40, 50, 20, 70, 80, 90))
			root.pointers(1, old{10, 61, 1, 0, 32}, old{61, 100, 1, 32, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7).Data)
			root.pointers(2, old{10, 100, 1, 0, 56})
			s, _ := read()
			var cut uint32
			for _, seg := range segmentsOf(s.Channels[1]) {
				for _, q := range seg.Pointers.All() {
					if q.First >= 61 {
						Expect(q.Last).To(BeNumerically(">=", 61))
						continue
					}
					Expect(q.Last).To(BeNumerically("<", 61))
					cut += q.Samples
				}
			}
			Expect(cut).To(BeNumerically("<=", 3))
			Expect(warned(indexCut)).To(ConsistOf(HaveKeyWithValue("kept", uint32(3))))
		})

		It("Should cut a lost last stamp of an older index pointer, with the sample "+
			"that it timed", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 0, 4, 5, 6))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 1, 24, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
			root.pointers(2, old{1, 7, 1, 0, 48})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal([]state.Pointer{
				ptr(1, 2, 1, 0, 0, 16, 2),
				ptr(4, 6, 2, 0, 24, 24, 3),
			}))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(1, 2, 1, 0, 0, 16, 2),
				ptr(4, 6, 2, 0, 24, 24, 3),
			}))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(8)),
			)))
		})

		It("Should stop the data at an index pointer whose last stamp is past its "+
			"range, and never give it the stamps of a later pointer", func() {
			root.channel(idx(1))
			// Nothing tells how many stamps the first pointer held.
			root.file(1, 1, stamps(1, 2, 9, 4, 5, 6))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 1, 24, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
			root.pointers(2, old{1, 7, 1, 0, 48})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(32)),
			)))
		})

		It(
			"Should cut the samples of an index pointer that lost every stamp, and keep "+
				"those of the next one",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 3, 0, 0, 0, 7, 8, 9))
				root.pointers(
					1,
					old{1, 4, 1, 0, 24},
					old{4, 7, 1, 24, 24},
					old{7, 10, 1, 48, 24},
				)
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9).Data)
				root.pointers(2, old{1, 10, 1, 0, 72})
				s, _ := read()
				Expect(s.Limits.Alignments).To(BeEquivalentTo(3))
				Expect(pointersOf(s.Channels[0], 0)).To(Equal([]state.Pointer{
					ptr(1, 3, 1, 0, 0, 24, 3),
					ptr(7, 9, 2, 0, 48, 24, 3),
				}))
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
					ptr(1, 3, 1, 0, 0, 24, 3),
					ptr(7, 9, 2, 0, 48, 24, 3),
				}))
				Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("offset", uint32(24)),
					HaveKeyWithValue("bytes", uint32(24)),
				)))
			},
		)

		It("Should cut a data pointer that starts in the range of an emptied index "+
			"pointer", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 0, 0, 0, 7, 8, 9))
			root.pointers(
				1,
				old{1, 4, 1, 0, 24},
				old{4, 7, 1, 24, 24},
				old{7, 10, 1, 48, 24},
			)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](5, 6, 7, 8, 9).Data)
			root.pointers(2, old{5, 10, 1, 0, 40})
			s, chs := read()
			Expect(chs).To(HaveLen(2))
			Expect(s.Channels).To(HaveLen(1))
			Expect(warned(noStart)).To(Equal([]map[string]any{{
				"key":     uint32(2),
				"channel": "data",
				"file":    "2/1.domain",
				"offset":  uint32(0),
				"bytes":   uint32(40),
				"index":   uint32(1),
			}}))
		})

		It("Should cut a data pointer that starts where the range of an emptied index "+
			"pointer overlaps one in another file", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 0, 0, 0))
			root.file(1, 2, stamps(6, 7, 8, 9, 10, 11))
			// A corrupt index.domain ends the second pointer past the start of the
			// third.
			root.pointers(
				1,
				old{1, 4, 1, 0, 24},
				old{4, 20, 1, 24, 24},
				old{6, 12, 2, 0, 48},
			)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](7, 8, 9, 10, 11).Data)
			root.pointers(2, old{7, 12, 1, 0, 40})
			s, _ := read()
			Expect(s.Channels).To(HaveLen(1))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(0)),
				HaveKeyWithValue("bytes", uint32(40)),
			)))
		})

		DescribeTable("Should cut a data pointer whose first stamp is lost, where the "+
			"samples of the pointer before it do not end at the lost stamps",
			func(size uint32, held int) {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 0, 0, 60, 70))
				root.pointers(1, old{10, 71, 1, 0, 56})
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV(make([]int64, 1+held)...).Data)
				root.file(2, 2, telem.NewSeriesV[int64](50, 60, 70).Data)
				root.pointers(
					2,
					old{10, 11, 1, 0, 8},
					old{11, 41, 1, 8, size},
					old{41, 71, 2, 0, 24},
				)
				s, _ := read()
				Expect(segmentsOf(s.Channels[1])).To(ConsistOf(
					HaveField("File", uint16(1)),
				))
				Expect(warned(noStart)).To(ConsistOf(
					HaveKeyWithValue("file", "2/2.domain"),
				))
			},
			Entry("it ends past its file", uint32(24), 2),
			Entry("it holds too few samples", uint32(8), 1),
			Entry("it holds too many samples", uint32(40), 5),
		)

		It("Should not count back from the end of a data pointer that ends past its "+
			"file", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 0, 0, 50, 60, 70))
			root.pointers(1, old{10, 71, 1, 0, 56})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](10, 20, 30).Data)
			root.file(2, 2, telem.NewSeriesV[int64](40, 50).Data)
			root.file(2, 3, telem.NewSeriesV[int64](70).Data)
			root.pointers(
				2,
				old{10, 31, 1, 0, 24},
				old{31, 61, 2, 0, 24},
				old{61, 71, 3, 0, 8},
			)
			s, _ := read()
			Expect(segmentsOf(s.Channels[1])).To(ConsistOf(
				HaveField("File", uint16(1)),
				HaveField("File", uint16(3)),
			))
			Expect(warned(noStart)).To(ConsistOf(
				HaveKeyWithValue("file", "2/2.domain"),
			))
		})

		It("Should count back from the end of a data pointer whose first stamp is "+
			"lost past stamps that repeat earlier ones", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 0, 0, 40))
			// The clock jumped back to 35 after the roll.
			root.file(1, 2, stamps(35, 41, 60))
			root.pointers(1, old{10, 41, 1, 0, 32}, old{41, 61, 2, 0, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](10, 20, 30, 40, 35, 41, 60).Data)
			root.pointers(
				2,
				old{10, 21, 1, 0, 16},
				old{21, 42, 1, 16, 32},
				old{42, 61, 1, 48, 8},
			)
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(10, 10, 1, 0, 0, 8, 1),
				ptr(40, 40, 1, 3, 24, 8, 1),
				ptr(41, 41, 2, 1, 40, 8, 1),
				ptr(60, 60, 2, 2, 48, 8, 1),
			}))
		})

		It("Should keep an index pointer whose file is missing as a mark, and cut the "+
			"data that starts in its range", func() {
			root.channel(idx(1))
			root.file(1, 2, stamps(4, 5, 6))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 2, 0, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](2, 3, 4, 5, 6).Data)
			root.pointers(2, old{2, 7, 1, 0, 40})
			s, chs := read()
			Expect(chs).To(HaveLen(2))
			Expect(s.Channels).To(HaveLen(1))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(4, 6, 1, 0, 0, 24, 3)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(0)),
				HaveKeyWithValue("bytes", uint32(40)),
			)))
		})

		It("Should stop the data at an index pointer whose file is missing, and never "+
			"give it the stamps of a later pointer", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.file(1, 3, stamps(7, 8, 9))
			root.pointers(
				1,
				old{1, 4, 1, 0, 24},
				old{4, 7, 2, 0, 24},
				old{7, 10, 3, 0, 24},
			)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9).Data)
			root.pointers(2, old{1, 10, 1, 0, 72})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(24)),
				HaveKeyWithValue("bytes", uint32(48)),
			)))
		})

		It("Should not give the samples after a piece that a bad stamp ended the "+
			"stamps of a later pointer", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 0, 4, 5, 6, 7, 8, 9))
			root.pointers(1, old{1, 7, 1, 0, 48}, old{7, 10, 1, 48, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			// An explicit end reaches into the next index pointer.
			root.pointers(2, old{1, 10, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(8)),
			)))
		})

		It("Should empty an index pointer whose first stamp is at or past the end of "+
			"its range, with the data that it times", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3, 9, 10, 11))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 1, 24, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
			root.pointers(2, old{1, 7, 1, 0, 48})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(warned(pastEnd)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"file":    "1/1.domain",
				"offset":  uint32(24),
				"stamps":  uint32(3),
				"start":   telem.TimeStamp(4).String(),
				"end":     telem.TimeStamp(7).String(),
			}}))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(24)),
				HaveKeyWithValue("bytes", uint32(24)),
			)))
		})

		It("Should give a time that pointers in two files claim to neither", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 9))
			root.file(1, 2, stamps(5, 6))
			root.pointers(1, old{1, 10, 1, 0, 24}, old{5, 12, 2, 0, 16})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			root.file(2, 2, telem.NewSeriesV[int64](4, 5).Data)
			root.pointers(2, old{1, 10, 1, 0, 24}, old{5, 12, 2, 0, 16})
			s, _ := read()
			for _, ch := range s.Channels {
				Expect(segmentsOf(ch)).To(HaveLen(1))
				Expect(pointersOf(ch, 0)).To(Equal(
					[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
				))
			}
			Expect(warned(trimmed)).To(ConsistOf(
				HaveKeyWithValue("file", "1/1.domain"),
				HaveKeyWithValue("file", "2/1.domain"),
			))
			Expect(warned(badRecord)).To(ConsistOf(
				HaveKeyWithValue("file", "1/2.domain"),
				HaveKeyWithValue("file", "2/2.domain"),
			))
		})

		It("Should cut the stamps that an old index file repeats from the file before "+
			"it, with the data that they time, and warn with the channel and the cut "+
			"time range", func() {
			root.channel(idx(1))
			s := telem.SecondTS
			root.file(1, 1, stamps(10*s, 20*s, 30*s))
			// The writer rolled to a new file and wrote 20 s and 30 s again.
			root.file(1, 2, stamps(20*s, 30*s, 40*s, 50*s))
			root.pointers(
				1,
				old{10 * s, 30*s + 1, 1, 0, 24},
				old{30*s + 1, 50*s + 1, 2, 0, 32},
			)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			root.file(2, 2, telem.NewSeriesV[int64](2, 3, 4, 5).Data)
			root.pointers(
				2,
				old{10 * s, 30*s + 1, 1, 0, 24},
				old{30*s + 1, 50*s + 1, 2, 0, 32},
			)
			snap, _ := read()
			Expect(pointersOf(snap.Channels[0], 1)).To(Equal(
				[]state.Pointer{ptr(40*s, 50*s, 2, 2, 16, 16, 2)},
			))
			Expect(pointersOf(snap.Channels[1], 1)).To(Equal(
				[]state.Pointer{ptr(40*s, 50*s, 2, 2, 16, 16, 2)},
			))
			Expect(warned(notRising)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"start":   (20 * s).String(),
				"end":     (30 * s).String(),
				"keys":    []any{uint32(2)},
				"file":    "1/2.domain",
				"samples": uint32(2),
			}}))
		})

		It("Should cut an old index file whose stamps all repeat stamps of the file "+
			"before it, and warn with the channel and the cut time range", func() {
			root.channel(idx(1))
			s := telem.SecondTS
			root.file(1, 1, stamps(10*s, 20*s, 30*s, 40*s))
			// The clock jumped back past a roll, so the new file holds only old stamps.
			root.file(1, 2, stamps(20*s, 30*s))
			root.pointers(
				1,
				old{10 * s, 40*s + 1, 1, 0, 32},
				old{40*s + 1, 50*s + 1, 2, 0, 16},
			)
			snap, _ := read()
			Expect(segmentsOf(snap.Channels[0])).To(HaveLen(1))
			Expect(pointersOf(snap.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(10*s, 40*s, 1, 0, 0, 32, 4)},
			))
			Expect(warned(notRising)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("channel", "idx"),
				HaveKeyWithValue("start", (20*s).String()),
				HaveKeyWithValue("end", (30*s).String()),
				HaveKeyWithValue("samples", uint32(2)),
			)))
		})

		It("Should cut the stamps that an old index file repeats from below the range "+
			"of the pointer before it, and keep each stamp that rises past them",
			func() {
				root.channel(idx(1))
				s := telem.SecondTS
				root.file(1, 1, stamps(10*s, 20*s, 30*s, 35*s, 40*s))
				// The clock jumped back to 30 s after the roll, below the start of the
				// second session in the file before.
				root.file(1, 2, stamps(30*s, 35*s, 40*s, 45*s, 55*s))
				ptrs := []old{
					{10 * s, 30*s + 1, 1, 0, 24},
					{35 * s, 40*s + 1, 1, 24, 16},
					{40*s + 1, 55*s + 1, 2, 0, 40},
				}
				root.pointers(1, ptrs...)
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data)
				root.file(2, 2, telem.NewSeriesV[int64](3, 4, 5, 6, 7).Data)
				root.pointers(2, ptrs...)
				snap, _ := read()
				for i := range 2 {
					Expect(pointersOf(snap.Channels[i], 1)).To(Equal(
						[]state.Pointer{ptr(45*s, 55*s, 3, 3, 24, 16, 2)},
					))
				}
				Expect(warned(notRising)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("start", (30*s).String()),
					HaveKeyWithValue("end", (40*s).String()),
					HaveKeyWithValue("file", "1/2.domain"),
					HaveKeyWithValue("samples", uint32(3)),
				)))
			})

		It("Should keep the stamps of an old index file that rise past the stamps "+
			"before it, where its clock jumped back below the first pointer after a "+
			"roll", func() {
			root.channel(idx(1))
			s := telem.SecondTS
			root.file(1, 1, stamps(10*s, 20*s, 30*s))
			// The clock jumped back to 2 s after the roll, then stepped forward.
			root.file(1, 2, stamps(2*s, 3*s, 45*s, 55*s))
			ptrs := []old{{10 * s, 30*s + 1, 1, 0, 24}, {30*s + 1, 55*s + 1, 2, 0, 32}}
			root.pointers(1, ptrs...)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			root.file(2, 2, telem.NewSeriesV[int64](4, 5, 6, 7).Data)
			root.pointers(2, ptrs...)
			snap, _ := read()
			for i := range 2 {
				Expect(pointersOf(snap.Channels[i], 1)).To(Equal(
					[]state.Pointer{ptr(45*s, 55*s, 2, 2, 16, 16, 2)},
				))
			}
			Expect(warned(notRising)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("start", (2*s).String()),
				HaveKeyWithValue("end", (3*s).String()),
				HaveKeyWithValue("samples", uint32(2)),
			)))
			Expect(warned(below)).To(BeEmpty())
		})

		It("Should empty a pointer of an index whose stamps fall below the first "+
			"pointer and never rise into its range, with the data that it times",
			func() {
				root.channel(idx(1))
				s := telem.SecondTS
				root.file(1, 1, stamps(10*s, 20*s, 30*s))
				root.file(1, 2, stamps(2*s, 3*s))
				ptrs := []old{
					{10 * s, 30*s + 1, 1, 0, 24},
					{30*s + 1, 40*s + 1, 2, 0, 16},
				}
				root.pointers(1, ptrs...)
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
				root.file(2, 2, telem.NewSeriesV[int64](4, 5).Data)
				root.pointers(2, ptrs...)
				snap, _ := read()
				Expect(snap.Limits.Alignments).To(BeEquivalentTo(2))
				for i := range 2 {
					Expect(segmentsOf(snap.Channels[i])).To(HaveLen(1))
					Expect(pointersOf(snap.Channels[i], 0)).To(Equal(
						[]state.Pointer{ptr(10*s, 30*s, 1, 0, 0, 24, 3)},
					))
				}
				Expect(warned(below)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("file", "1/2.domain"),
					HaveKeyWithValue("stamps", uint32(2)),
				)))
				Expect(warned(notRising)).To(BeEmpty())
			})

		It("Should cut the stamps below the first pointer from a pointer whose last "+
			"stamp is inside its range, where no pointer before it keeps a stamp",
			func() {
				root.channel(idx(1))
				s := telem.SecondTS
				// A crash left zeros in place of the first file and of the first stamp
				// after the roll.
				root.file(1, 1, stamps(0, 0, 0))
				root.file(1, 2, stamps(0, 45*s, 55*s))
				ptrs := []old{
					{10 * s, 30*s + 1, 1, 0, 24},
					{30*s + 1, 55*s + 1, 2, 0, 24},
				}
				root.pointers(1, ptrs...)
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
				root.file(2, 2, telem.NewSeriesV[int64](4, 5, 6).Data)
				root.pointers(2, ptrs...)
				snap, _ := read()
				for i := range 2 {
					Expect(segmentsOf(snap.Channels[i])).To(HaveLen(1))
					Expect(pointersOf(snap.Channels[i], 0)).To(Equal(
						[]state.Pointer{ptr(45*s, 55*s, 1, 1, 8, 16, 2)},
					))
				}
				Expect(warned(below)).To(ConsistOf(
					HaveKeyWithValue("file", "1/1.domain"),
				))
				Expect(warned(notRising)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("start", telem.TimeStamp(0).String()),
					HaveKeyWithValue("samples", uint32(1)),
				)))
			})

		It("Should keep the data of an index pointer whose stamps all fall below its "+
			"range, where its clock jumped back past a roll", func() {
			root.channel(idx(1))
			s := telem.SecondTS
			root.file(1, 1, stamps(10*s, 12*s))
			root.file(1, 2, stamps(0, 0))
			// The clock jumped back below the range of the file before, and an explicit
			// end closed the range.
			root.file(1, 3, stamps(14*s, 18*s))
			ptrs := []old{
				{10 * s, 20*s + 1, 1, 0, 16},
				{20*s + 1, 30*s + 1, 2, 0, 16},
				{30*s + 1, 50*s + 1, 3, 0, 16},
			}
			root.pointers(1, ptrs...)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2).Data)
			root.file(2, 2, telem.NewSeriesV[int64](3, 4).Data)
			root.file(2, 3, telem.NewSeriesV[int64](5, 6).Data)
			root.pointers(2, ptrs...)
			snap, _ := read()
			for i := range 2 {
				Expect(pointersOf(snap.Channels[i], 1)).To(Equal(
					[]state.Pointer{ptr(14*s, 18*s, 2, 0, 0, 16, 2)},
				))
			}
			Expect(
				warned(noStamps),
			).To(ConsistOf(HaveKeyWithValue("file", "2/2.domain")))
		})

		It("Should keep the data of an index pointer whose stamps all fall below its "+
			"range and whose last one is lost", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 12))
			root.file(1, 2, stamps(14, 18, 0))
			ptrs := []old{{10, 21, 1, 0, 16}, {30, 50, 2, 0, 24}}
			root.pointers(1, ptrs...)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2).Data)
			root.file(2, 2, telem.NewSeriesV[int64](3, 4, 5).Data)
			root.pointers(2, ptrs...)
			snap, _ := read()
			for _, ch := range snap.Channels {
				Expect(pointersOf(ch, 1)).To(Equal(
					[]state.Pointer{ptr(14, 18, 2, 0, 0, 16, 2)},
				))
			}
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("file", "2/2.domain"),
				HaveKeyWithValue("offset", uint32(16)),
			)))
		})

		It("Should cut the data samples of an index pointer whose stamps all repeat, "+
			"from a data pointer that crosses into the next index pointer", func() {
			root.channel(idx(1))
			s := telem.SecondTS
			root.file(1, 1, stamps(10*s, 20*s, 30*s, 40*s))
			// The clock jumped back past a roll, so the second file holds only old
			// stamps.
			root.file(1, 2, stamps(20*s, 30*s))
			root.file(1, 3, stamps(60*s, 70*s))
			root.pointers(
				1,
				old{10 * s, 40*s + 1, 1, 0, 32},
				old{40*s + 1, 50*s + 1, 2, 0, 16},
				old{50*s + 1, 70*s + 1, 3, 0, 16},
			)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4).Data)
			root.file(2, 2, telem.NewSeriesV[int64](2, 3, 6, 7).Data)
			root.pointers(
				2,
				old{10 * s, 40*s + 1, 1, 0, 32},
				old{40*s + 1, 70*s + 1, 2, 0, 32},
			)
			snap, _ := read()
			Expect(pointersOf(snap.Channels[1], 1)).To(Equal(
				[]state.Pointer{ptr(60*s, 70*s, 3, 0, 16, 16, 2)},
			))
			Expect(warned(noStamps)).To(BeEmpty())
		})

		It(
			"Should start a data pointer at its own stamp, past a lost one that is above "+
				"the last stamp of its index pointer",
			func() {
				root.channel(idx(1))
				// A lost block left 50 inside the stamps of the index pointer.
				root.file(1, 1, stamps(1, 50, 2, 3))
				root.pointers(1, old{1, 60, 1, 0, 32})
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4).Data)
				root.pointers(2, old{1, 2, 1, 0, 8}, old{2, 4, 1, 8, 24})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
					ptr(1, 1, 1, 0, 0, 8, 1),
					ptr(2, 3, 1, 2, 8, 16, 2),
				}))
				Expect(warned(noStamps)).To(Equal([]map[string]any{{
					"key":     uint32(2),
					"channel": "data",
					"file":    "2/1.domain",
					"offset":  uint32(24),
					"bytes":   uint32(8),
					"index":   uint32(1),
				}}))
			},
		)

		It("Should give a variable-type piece the stamp of its last sample, where a "+
			"lost block left a zero among the stamps of its index pointer", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(5, 6, 0, 9, 9))
			root.pointers(1, old{1, 20, 1, 0, 40})
			root.channel(data(telem.StringT))
			// The bytes have room for three prefixes, so the first count is of stamps.
			root.file(2, 1, strs("abcdefgh"))
			root.pointers(2, old{5, 6, 1, 0, 12})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(5, 5, 1, 0, 0, 12, 1)},
			))
		})

		It(
			"Should give a variable-type piece only the bytes of its timed samples, where "+
				"a lost block took the last stamps of a group of equal stamps",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(7, 7, 0, 0))
				root.pointers(1, old{7, 8, 1, 0, 32})
				root.channel(data(telem.StringT))
				root.file(2, 1, strs("a", "b", "c", "d"))
				root.pointers(2, old{7, 8, 1, 0, 20})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal(
					[]state.Pointer{ptr(7, 7, 1, 0, 0, 10, 2)},
				))
				Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("offset", uint32(10)),
					HaveKeyWithValue("bytes", uint32(10)),
				)))
			},
		)

		It(
			"Should give a variable-type piece only the bytes of its timed samples, where "+
				"the index lost an uncounted number of stamps after its last good one",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(7, 7, 9))
				root.pointers(1, old{7, 8, 1, 0, 24})
				root.channel(data(telem.StringT))
				root.file(2, 1, strs("a", "b", "c"))
				root.pointers(2, old{7, 8, 1, 0, 15})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal(
					[]state.Pointer{ptr(7, 7, 1, 0, 0, 10, 2)},
				))
				Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("offset", uint32(10)),
					HaveKeyWithValue("bytes", uint32(5)),
				)))
			},
		)

		It(
			"Should count the samples of a variable-type pointer whose bytes are too few "+
				"for the stamps of its index pointer",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(5, 6, 7))
				root.pointers(1, old{5, 8, 1, 0, 24})
				root.channel(data(telem.StringT))
				root.file(2, 1, strs("a"))
				root.pointers(2, old{5, 8, 1, 0, 5})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal(
					[]state.Pointer{ptr(5, 5, 1, 0, 0, 5, 1)},
				))
			},
		)

		It("Should give a piece of a data pointer no more samples than the pointer "+
			"holds, and no stamp at or past its end, where the stamps of its index "+
			"pointer do not rise", func() {
			root.channel(idx(1))
			// A damaged file holds a stamp above the two after it.
			root.file(1, 1, stamps(5, 9, 6, 7, 20))
			root.pointers(1, old{1, 21, 1, 0, 40})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](7, 8).Data)
			root.pointers(2, old{5, 8, 1, 0, 16})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(5, 5, 1, 0, 0, 8, 1)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(8)),
				HaveKeyWithValue("bytes", uint32(8)),
			)))
		})

		DescribeTable("Should drop an index pointer that repeats the start of the "+
			"pointer before it, and keep the data that the first one times", func(
			copied old,
		) {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 11, 12, 20, 21))
			root.pointers(1, old{10, 13, 1, 0, 24}, old{20, 22, 1, 24, 16}, copied)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](10, 11, 12, 20, 21).Data)
			root.pointers(2, old{10, 13, 1, 0, 24}, old{20, 22, 1, 24, 16})
			s, _ := read()
			for i := range 2 {
				Expect(pointersOf(s.Channels[i], 0)).To(Equal([]state.Pointer{
					ptr(10, 12, 1, 0, 0, 24, 3),
					ptr(20, 21, 2, 0, 24, 16, 2),
				}))
			}
			Expect(warned(badRecord)).To(Equal([]map[string]any{{
				"key":     uint32(1),
				"channel": "idx",
				"file":    "1/1.domain",
				"offset":  uint32(24),
				"bytes":   copied.size,
				"start":   copied.start.String(),
				"end":     copied.end.String(),
			}}))
		},
			Entry("an exact copy", old{20, 22, 1, 24, 16}),
			// A rewrite that stopped part way left the record as it was before a commit
			// grew it.
			Entry("a stale copy", old{20, 21, 1, 24, 8}),
		)

		It("Should not time data with a lost first stamp of an index record whose "+
			"start a power cut left as zeros", func() {
			root.channel(idx(1))
			// The stamp at 322 before the last one is lost.
			root.file(1, 1, stamps(0, 322))
			// A sector of zeros holds the first 59 records and the first 2 bytes of
			// the last one, whose start was 322.
			root.pointers(1, append(make([]old, 59), old{0, 323, 1, 0, 16})...)
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](321, 322, 322).Data)
			root.pointers(2, old{321, 323, 1, 0, 24})
			s, _ := read()
			Expect(s.Channels).To(HaveLen(1))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(322, 322, 1, 1, 8, 8, 1)},
			))
			Expect(warned(
				"cut a data pointer whose first stamp is lost, since nothing tells which " +
					"stamps time its samples",
			)).To(HaveLen(1))
		})

		It("Should keep each data sample at its own stamp, where an index record "+
			"whose start a power cut left as zeros lost its first and last stamps",
			func() {
				root.channel(idx(1))
				// The stamps at 367 and 377 are lost.
				root.file(1, 1, stamps(0, 369, 371, 373, 375, 0))
				// A sector of zeros holds the first 59 records and the first 2 bytes of
				// the last one of each key, whose start was 367.
				root.pointers(1, append(make([]old, 59), old{0, 378, 1, 0, 48})...)
				root.channel(data(telem.Int64T))
				root.file(
					2,
					1,
					telem.NewSeriesV[int64](367, 369, 371, 373, 375, 377).Data,
				)
				root.pointers(2, append(make([]old, 59), old{0, 378, 1, 0, 48})...)
				s, _ := read()
				Expect(s.Channels).To(HaveLen(2))
				Expect(pointersOf(s.Channels[1], 0)).To(ConsistOf(SatisfyAll(
					HaveField("Alignment", telem.NewAlignment(1, 0)),
					HaveField("Offset", uint32(0)),
					HaveField("Samples", uint32(6)),
				)))
			})

		It("Should not give a cut variable-type pointer the bytes of samples past its "+
			"end, where its last sample has a lost stamp", func() {
			root.channel(idx(1))
			// A lost block took the last three stamps of the first index pointer.
			root.file(1, 1, append(stamps(292, 294, 296, 0, 0, 0), stamps(400)...))
			root.pointers(1, old{292, 303, 1, 0, 48}, old{400, 401, 1, 48, 8})
			root.channel(data(telem.StringT))
			// The record crosses the gap, and its bytes hold five samples.
			text := strs("a", "b", "c", "d", "e")
			root.file(2, 1, text)
			root.pointers(2, old{292, 401, 1, 0, uint32(len(text))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(292, 296, 1, 0, 0, 15, 3)},
			))
		})

		It("Should not give a cut variable-type pointer the bytes of samples past its "+
			"end, where lost stamps can repeat its last good one", func() {
			root.channel(idx(1))
			// The lost stamps can only repeat 12.
			root.file(1, 1, append(stamps(10, 11, 12, 0, 0), stamps(20)...))
			root.pointers(1, old{10, 13, 1, 0, 40}, old{20, 21, 1, 40, 8})
			root.channel(data(telem.StringT))
			text := strs("a", "b", "c", "d")
			root.file(2, 1, text)
			root.pointers(2, old{10, 21, 1, 0, uint32(len(text))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(10, 12, 1, 0, 0, 15, 3)},
			))
		})

		It("Should not give a cut variable-type pointer the bytes of samples past its "+
			"end, where good stamps repeat its last one", func() {
			root.channel(idx(1))
			root.file(1, 1, append(stamps(10, 11, 12, 12, 12), stamps(20)...))
			root.pointers(1, old{10, 13, 1, 0, 40}, old{20, 21, 1, 40, 8})
			root.channel(data(telem.StringT))
			text := strs("aaaa", "bbbb", "cccc")
			root.file(2, 1, text)
			root.pointers(2, old{10, 21, 1, 0, uint32(len(text))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(10, 12, 1, 0, 0, 24, 3)},
			))
		})

		It("Should end a cut variable-type pointer at the next good stamp after the "+
			"lost stamp of its last sample", func() {
			root.channel(idx(1))
			// A lost block took two stamps in the middle of the first index pointer.
			root.file(1, 1, append(stamps(10, 11, 0, 0, 14, 15), stamps(30)...))
			root.pointers(1, old{10, 16, 1, 0, 48}, old{30, 31, 1, 48, 8})
			root.channel(data(telem.StringT))
			text := strs("a", "b", "c")
			root.file(2, 1, text)
			root.pointers(2, old{10, 31, 1, 0, uint32(len(text))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(10, 11, 1, 0, 0, 10, 2)},
			))
		})

		It("Should end the first side of a variable-type pointer cut by a byte "+
			"clash at a good stamp of the next index pointer", func() {
			root.channel(idx(1))
			// A lost block took the tail of the first index pointer.
			root.file(1, 1, append(stamps(10, 11, 0, 0, 14, 15), stamps(30)...))
			root.pointers(1, old{10, 14, 1, 0, 32}, old{14, 16, 1, 32, 16},
				old{30, 31, 1, 48, 8})
			root.channel(data(telem.StringT))
			text := strs("a", "b", "c", "d", "e", "f")
			root.file(2, 1, text)
			root.pointers(2, old{10, 16, 1, 0, 30}, old{30, 31, 1, 15, 5})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(10, 11, 1, 0, 0, 10, 2),
				ptr(14, 15, 2, 0, 20, 10, 2),
			}))
		})

		It("Should keep the samples of a byte-clash piece past a time clash, where "+
			"the stamp after its last sample is good", func() {
			root.channel(idx(1))
			root.file(1, 1, append(stamps(10, 11, 12, 13, 14, 15), stamps(30)...))
			root.pointers(1, old{10, 16, 1, 0, 48}, old{30, 31, 1, 48, 8})
			root.channel(data(telem.StringT))
			text := strs("a", "b", "c", "d", "e", "f")
			root.file(2, 1, text)
			root.file(2, 2, strs("x"))
			root.pointers(2, old{10, 16, 1, 0, 30}, old{30, 31, 1, 15, 5},
				old{11, 12, 2, 0, 5})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(10, 10, 1, 0, 0, 5, 1),
				ptr(12, 12, 1, 2, 10, 5, 1),
				ptr(14, 15, 1, 4, 20, 10, 2),
			}))
		})

		It("Should not count a data record from an end that its index does not reach, "+
			"where a sector edge tore its start", func() {
			root.channel(idx(1))
			// The index record is from before the write that added the stamp at 344.
			root.file(1, 1, stamps(342, 344))
			root.pointers(1, old{341, 343, 1, 0, 8})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](342, 344).Data)
			// A sector of zeros holds the first 59 records, and a sector edge splits
			// the start of the last one.
			root.pointers(2, append(make([]old, 59), old{341, 345, 1, 0, 16})...)
			s, _ := read()
			Expect(s.Channels).To(HaveLen(1))
		})

		It("Should log each record that a power cut left as zeros", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2))
			root.pointers(1, old{1, 3, 1, 0, 16}, old{})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2).Data)
			root.pointers(2, old{}, old{1, 3, 1, 0, 16})
			s, _ := read()
			for _, ch := range s.Channels {
				Expect(pointersOf(ch, 0)).To(Equal(
					[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
				))
			}
			Expect(warned(badRecord)).To(ConsistOf(
				HaveKeyWithValue("file", "1/index.domain"),
				HaveKeyWithValue("file", "2/index.domain"),
			))
		})

		It(
			"Should drop the bytes that two data pointers claim for other times",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 10, 11))
				root.pointers(1, old{1, 20, 1, 0, 32})
				root.channel(data(telem.StringT))
				root.file(2, 1, strs("a", "bb", "c"))
				// A corrupt index.domain gives the bytes of "bb" to both pointers.
				root.pointers(2, old{1, 3, 1, 0, 11}, old{10, 20, 1, 5, 11})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
					ptr(1, 1, 1, 0, 0, 5, 1),
				}))
				Expect(warned(trimmed)).To(ConsistOf(
					HaveKeyWithValue("offset", uint32(0)),
				))
				Expect(warned(badRecord)).To(ConsistOf(
					HaveKeyWithValue("offset", uint32(5)),
				))
			},
		)

		DescribeTable(
			"Should move a bound of a data pointer that an old delete stored one "+
				"sample off, and log it",
			func(d old, values []telem.TimeStamp, want state.Pointer) {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 40))
				root.pointers(1, old{10, 41, 1, 0, 32})
				root.channel(data(telem.Int64T))
				root.file(2, 1, stamps(values...))
				root.pointers(2, d)
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{want}))
				Expect(warned(moved)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("file", "2/1.domain"),
					HaveKeyWithValue("start", want.First.String()),
				)))
			},
			Entry(
				"a start one stamp early",
				old{10, 41, 1, 0, 24},
				[]telem.TimeStamp{20, 30, 40},
				ptr(20, 40, 1, 1, 0, 24, 3),
			),
			Entry(
				"a start 1 ns after a stamp, one stamp early",
				old{11, 41, 1, 0, 16},
				[]telem.TimeStamp{30, 40},
				ptr(30, 40, 1, 2, 0, 16, 2),
			),
			Entry(
				"an end one stamp early",
				old{10, 30, 1, 0, 24},
				[]telem.TimeStamp{10, 20, 30},
				ptr(10, 30, 1, 0, 0, 24, 3),
			),
		)

		DescribeTable("Should keep the bounds of a data pointer on a clock that falls",
			func(d old, values []telem.TimeStamp, want state.Pointer) {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 40, 50, 25, 60))
				root.pointers(1, old{10, 61, 1, 0, 56})
				root.channel(data(telem.Int64T))
				root.file(2, 1, stamps(values...))
				root.pointers(2, d)
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{want}))
				Expect(warned(moved)).To(BeEmpty())
			},
			Entry(
				"with a start one stamp early",
				old{10, 41, 1, 0, 24},
				[]telem.TimeStamp{20, 30, 40},
				ptr(10, 30, 1, 0, 0, 24, 3),
			),
			Entry(
				"with an end one stamp early",
				old{10, 30, 1, 0, 24},
				[]telem.TimeStamp{10, 20, 30},
				ptr(10, 20, 1, 0, 0, 16, 2),
			),
		)

		It(
			"Should move the end of a data pointer that starts 1 ns after a stamp, with "+
				"one sample more than stamps",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 40))
				root.pointers(1, old{10, 41, 1, 0, 32})
				root.channel(data(telem.Int64T))
				root.file(2, 1, stamps(20, 30))
				root.pointers(2, old{11, 21, 1, 0, 16})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
					ptr(20, 30, 1, 1, 0, 16, 2),
				}))
				Expect(
					warned(moved),
				).To(ConsistOf(HaveKeyWithValue("file", "2/1.domain")))
			},
		)

		It("Should move the end of a data pointer that starts 1 ns after the last "+
			"stamp of the index pointer before it", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50))
			root.pointers(1, old{10, 21, 1, 0, 16}, old{21, 51, 1, 16, 24})
			root.channel(data(telem.Int64T))
			root.file(2, 1, stamps(30, 40))
			root.pointers(2, old{21, 31, 1, 0, 16})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(30, 40, 2, 0, 0, 16, 2),
			}))
			Expect(
				warned(moved),
			).To(ConsistOf(HaveKeyWithValue("file", "2/1.domain")))
		})

		It("Should cut the last sample of a data pointer with one sample more than "+
			"stamps, where another record holds the next stamp", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(30, 40, 50, 60))
			root.pointers(1, old{30, 61, 1, 0, 32})
			root.channel(data(telem.Int64T))
			root.file(2, 1, stamps(30, 40, 45, 50, 60))
			root.pointers(2, old{30, 50, 1, 0, 24}, old{50, 61, 1, 24, 16})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(30, 40, 1, 0, 0, 16, 2),
				ptr(50, 60, 1, 2, 24, 16, 2),
			}))
			Expect(
				warned(noStamps),
			).To(ConsistOf(HaveKeyWithValue("offset", uint32(16))))
			Expect(warned(moved)).To(BeEmpty())
		})

		It("Should keep the bounds of a data pointer with one stamp more than samples "+
			"and no stamp 1 ns before its end", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 40})
			root.channel(data(telem.Int64T))
			root.file(2, 1, stamps(10, 20, 30))
			root.pointers(2, old{10, 45, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(10, 30, 1, 0, 0, 24, 3),
			}))
			Expect(warned(moved)).To(BeEmpty())
		})

		It("Should keep the bounds of a data pointer with one stamp more than samples "+
			"whose index lost the stamp before its first one", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 0, 40, 50, 60))
			root.pointers(1, old{10, 61, 1, 0, 48})
			root.channel(data(telem.Int64T))
			root.file(2, 1, stamps(40, 50))
			root.pointers(2, old{40, 61, 1, 0, 16})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(40, 50, 1, 3, 0, 16, 2),
			}))
			Expect(warned(moved)).To(BeEmpty())
		})

		It("Should keep the end of a data pointer with one sample more than stamps "+
			"and a start that is not a stamp", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(20, 23, 26, 29, 32, 35, 38, 41, 44))
			root.pointers(1, old{20, 45, 1, 0, 72})
			root.channel(data(telem.Int64T))
			root.file(2, 1, stamps(31, 34))
			root.pointers(2, old{31, 35, 1, 0, 16})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(32, 32, 1, 4, 0, 8, 1),
			}))
			Expect(warned(moved)).To(BeEmpty())
		})

		It("Should keep the end of a data pointer that starts 1 ns after a stamp that "+
			"the index repeats, with one sample more than stamps", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 40, 50, 60))
			root.pointers(1, old{10, 61, 1, 0, 56})
			root.channel(data(telem.Int64T))
			// The write goes on in file 2 inside the repeats of 30, so its first sample
			// takes the second 30, below the start of its pointer.
			root.file(2, 1, stamps(10, 20, 30))
			root.file(2, 2, stamps(30, 40, 50))
			root.pointers(2, old{10, 31, 1, 0, 24}, old{31, 51, 2, 0, 24})
			s, _ := read()
			Expect(segmentsOf(s.Channels[1])).To(HaveExactElements(
				HaveField("File", uint16(1)),
				HaveField("File", uint16(2)),
			))
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(HaveField("Last",
				telem.TimeStamp(50))))
			Expect(warned(moved)).To(BeEmpty())
		})

		DescribeTable(
			"Should start a data file that a write goes on in inside a group "+
				"of equal stamps right after the samples of the file before it",
			func(dt telem.DataType, first, second []byte, cut uint32) {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
				root.pointers(1, old{10, 51, 1, 0, 56})
				root.channel(data(dt))
				// The samples of file 1 are at 10, 20, and the first 30. Those of file
				// 2
				// are at the other two 30s, 40, and 50, but its pointer starts at 31.
				root.file(2, 1, first)
				root.file(2, 2, second)
				root.pointers(
					2,
					old{10, 31, 1, 0, uint32(len(first))},
					old{31, 51, 2, 0, uint32(len(second))},
				)
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(ConsistOf(SatisfyAll(
					HaveField("First", telem.TimeStamp(10)),
					HaveField("Last", telem.TimeStamp(30)),
					HaveField("Samples", uint32(3)),
				)))
				Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
					HaveField("First", telem.TimeStamp(40)),
					HaveField("Last", telem.TimeStamp(50)),
					HaveField("Offset", cut),
					HaveField("Length", uint32(len(second))-cut),
					HaveField("Samples", uint32(2)),
				)))
				Expect(warned(onRepeats)).To(ConsistOf(SatisfyAll(
					HaveKeyWithValue("channel", "data"),
					HaveKeyWithValue("file", "2/2.domain"),
					HaveKeyWithValue("samples", uint32(2)),
					HaveKeyWithValue("bytes", cut),
					HaveKeyWithValue("stamp", telem.TimeStamp(30).String()),
				)))
				Expect(warned(noStamps)).To(BeEmpty())
			},
			Entry(
				"uint8",
				telem.Uint8T,
				[]byte{1, 2, 3},
				[]byte{4, 5, 6, 7},
				uint32(2),
			),
			Entry(
				"int64",
				telem.Int64T,
				telem.NewSeriesV[int64](1, 2, 3).Data,
				telem.NewSeriesV[int64](4, 5, 6, 7).Data,
				uint32(16),
			),
			Entry(
				"UUID",
				telem.UUIDT,
				make([]byte, 3*16),
				make([]byte, 4*16),
				uint32(32),
			),
		)

		It("Should read a text file that a write goes on in inside a group of equal "+
			"stamps as the old layout does", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 56})
			root.channel(data(telem.StringT))
			// Text has no count without a walk of every sample, so the samples of file
			// 2 take the stamps from its start on, as v0.62.1 reads them.
			first, second := strs("a", "b", "c"), strs("d", "e", "f", "g")
			root.file(2, 1, first)
			root.file(2, 2, second)
			root.pointers(
				2,
				old{10, 31, 1, 0, uint32(len(first))},
				old{31, 51, 2, 0, uint32(len(second))},
			)
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(40)),
				HaveField("Last", telem.TimeStamp(50)),
				HaveField("Offset", uint32(0)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(warned(onRepeats)).To(BeEmpty())
		})

		It("Should start a data file inside a group of equal stamps right after the "+
			"samples of the file before it when the write started before its first "+
			"stamp", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
			// A v0.62 writer opened at 5 stores 5 as the start of its first pointer.
			root.pointers(1, old{5, 51, 1, 0, 56})
			root.channel(data(telem.Uint8T))
			root.file(2, 1, []byte{1, 2, 3})
			root.file(2, 2, []byte{4, 5, 6, 7})
			root.pointers(2, old{5, 31, 1, 0, 3}, old{31, 51, 2, 0, 4})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(40)),
				HaveField("Last", telem.TimeStamp(50)),
				HaveField("Offset", uint32(2)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(warned(onRepeats)).To(ConsistOf(
				HaveKeyWithValue("samples", uint32(2)),
			))
			Expect(warned(noStamps)).To(BeEmpty())
		})

		It("Should keep a data file at its start inside a group of equal stamps when "+
			"its own count ends at the last stamp before its end", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 56})
			root.channel(data(telem.Uint8T))
			// A writer of only the data channel opened at 31, so file 2 holds the
			// samples of 40 and 50.
			root.file(2, 1, []byte{1, 2, 3})
			root.file(2, 2, []byte{4, 5})
			root.pointers(2, old{10, 31, 1, 0, 3}, old{31, 51, 2, 0, 2})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(40)),
				HaveField("Last", telem.TimeStamp(50)),
				HaveField("Offset", uint32(0)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(warned(onRepeats)).To(BeEmpty())
		})

		It("Should read a text file that a write goes on in inside a group of equal "+
			"stamps as the old layout does when a walk counted the file before it",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
				// The index has a hole from 21 to 30, so the conversion walks file 1.
				root.pointers(1, old{10, 21, 1, 0, 16}, old{30, 51, 1, 16, 40})
				root.channel(data(telem.StringT))
				first, second := strs("a", "b", "c"), strs("d", "e", "f", "g")
				root.file(2, 1, first)
				root.file(2, 2, second)
				root.pointers(
					2,
					old{10, 31, 1, 0, uint32(len(first))},
					old{31, 51, 2, 0, uint32(len(second))},
				)
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
					HaveField("First", telem.TimeStamp(40)),
					HaveField("Offset", uint32(0)),
				)))
				Expect(warned(onRepeats)).To(BeEmpty())
			},
		)

		It("Should keep a data file at its start inside a group of equal stamps when "+
			"the text file before it takes a sample for each stamp", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 56})
			root.channel(data(telem.StringT))
			// File 1 has room for a length prefix for each of its 5 stamps, so it takes
			// 5 samples with no walk, while it holds 3.
			first := strs("aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc")
			second := strs("d", "e", "f", "g")
			root.file(2, 1, first)
			root.file(2, 2, second)
			root.pointers(
				2,
				old{10, 31, 1, 0, uint32(len(first))},
				old{31, 51, 2, 0, uint32(len(second))},
			)
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(40)),
				HaveField("Last", telem.TimeStamp(50)),
				HaveField("Offset", uint32(0)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(warned(onRepeats)).To(BeEmpty())
		})

		It("Should start each data file of a group of equal stamps over both ends of "+
			"the file right after the samples of the file before it", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 10, 10, 20, 20, 20, 30, 30, 30))
			root.pointers(1, old{10, 31, 1, 0, 72})
			root.channel(data(telem.Uint8T))
			// Each file ends inside a group, and the next one goes on in it.
			root.file(2, 1, []byte{1, 2})
			root.file(2, 2, []byte{3, 4, 5})
			root.file(2, 3, []byte{6, 7, 8, 9})
			root.pointers(
				2,
				old{10, 11, 1, 0, 2},
				old{11, 21, 2, 0, 3},
				old{21, 31, 3, 0, 4},
			)
			s, _ := read()
			Expect(segmentsOf(s.Channels[1])).To(HaveLen(3))
			Expect(pointersOf(s.Channels[1], 0)).To(ConsistOf(SatisfyAll(
				HaveField("Last", telem.TimeStamp(10)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(20)),
				HaveField("Last", telem.TimeStamp(20)),
				HaveField("Offset", uint32(1)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(pointersOf(s.Channels[1], 2)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(30)),
				HaveField("Offset", uint32(1)),
				HaveField("Samples", uint32(3)),
			)))
			Expect(warned(onRepeats)).To(HaveExactElements(
				HaveKeyWithValue("file", "2/2.domain"),
				HaveKeyWithValue("file", "2/3.domain"),
			))
		})

		It("Should keep a data file at its start inside a group of equal stamps when "+
			"nothing proves where the file before it starts", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 48})
			root.channel(data(telem.Uint8T))
			// File 1 starts between two stamps, so its count proves no place for file
			// 2.
			root.file(2, 1, []byte{2, 3})
			root.file(2, 2, []byte{4, 5, 6})
			root.pointers(2, old{15, 31, 1, 0, 2}, old{31, 51, 2, 0, 3})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 1)).To(ConsistOf(SatisfyAll(
				HaveField("First", telem.TimeStamp(40)),
				HaveField("Offset", uint32(0)),
				HaveField("Samples", uint32(2)),
			)))
			Expect(warned(onRepeats)).To(BeEmpty())
			Expect(
				warned(noStamps),
			).To(ConsistOf(HaveKeyWithValue("file", "2/2.domain")))
		})

		It("Should not read the samples of a healthy text record", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50))
			root.pointers(1, old{10, 51, 1, 0, 40})
			root.channel(data(telem.StringT))
			text := strs("a", "bb", "ccc", "dddd", "eeeee")
			root.file(2, 1, text)
			root.pointers(2, old{10, 51, 1, 0, uint32(len(text))})
			var offs []int64
			c := cfg()
			c.FS = offsetFS{FS: fs, name: "2/1.domain", offs: &offs}
			s := MustSucceed(convert.Read(c)).Snapshot
			Expect(offs).To(BeEmpty())
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(10, 50, 1, 0, 0, uint32(len(text)), 5),
			}))
			Expect(logs.All()).To(BeEmpty())
		})

		It("Should read a text record with one stamp more than samples as the old "+
			"layout does", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(10, 20, 30, 40, 50, 60))
			root.pointers(1, old{10, 61, 1, 0, 48})
			root.channel(data(telem.StringT))
			// An old delete stored the start of a record of the samples at 30, 40, and
			// 50 one stamp early.
			text := strs("c", "d", "e")
			root.file(2, 1, text)
			root.pointers(2, old{20, 51, 1, 0, uint32(len(text))})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal([]state.Pointer{
				ptr(20, 40, 1, 1, 0, uint32(len(text)), 3),
			}))
			Expect(warned(
				"moved a bound of a data pointer that an old delete stored one sample off",
			)).To(BeEmpty())
		})

		It(
			"Should drop an index pointer whose bytes the pointer before it in its file "+
				"holds, with the data pointer that it times",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2))
				// A corrupt index.domain starts the second pointer inside the first
				// stamp, and the 8 bytes at offset 4 read as the stamp 2<<32, inside
				// its range.
				const stray = telem.TimeStamp(2 << 32)
				root.pointers(1, old{1, 3, 1, 0, 16}, old{stray, stray + 1, 1, 4, 8})
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
				root.pointers(2, old{1, 3, 1, 0, 16}, old{stray, stray + 1, 1, 16, 8})
				s, _ := read()
				Expect(pointersOf(s.Channels[0], 0)).To(Equal(
					[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
				))
				Expect(pointersOf(s.Channels[1], 0)).To(Equal(
					[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
				))
				Expect(warned(
					"dropped a pointer whose bytes the pointer before it in its file holds",
				)).To(Equal([]map[string]any{{
					"key":     uint32(1),
					"channel": "idx",
					"file":    "1/1.domain",
					"offset":  uint32(4),
					"end":     uint32(16),
					"samples": uint32(1),
				}}))
				Expect(warned(
					"dropped a data pointer whose index pointer the conversion dropped",
				)).To(Equal([]map[string]any{{
					"key":     uint32(2),
					"channel": "data",
					"file":    "2/1.domain",
					"offset":  uint32(16),
					"samples": uint32(1),
				}}))
			},
		)

		It("Should give a time that two data pointers claim to the one whose bytes "+
			"come later",
			func() {
				root.channel(idx(1))
				root.file(1, 1, stamps(1, 2, 3))
				root.pointers(1, old{1, 4, 1, 0, 24})
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
				// A corrupt index.domain holds the record twice.
				root.pointers(2, old{1, 4, 1, 0, 24}, old{1, 4, 1, 24, 24})
				s, _ := read()
				Expect(pointersOf(s.Channels[1], 0)).To(Equal(
					[]state.Pointer{ptr(1, 3, 1, 0, 24, 24, 3)},
				))
				Expect(warned(badRecord)).To(ConsistOf(
					HaveKeyWithValue("offset", uint32(0)),
				))
			},
		)

		It("Should cut the lost first stamp of an index pointer whose time range "+
			"starts below zero", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(-20, 30, 20))
			// A corrupt index.domain gives the last stamp to both pointers. The first
			// keeps the stamps before the start of the second, and its first stamp is
			// past that start.
			root.pointers(1, old{-10, 30, 1, 0, 24}, old{25, 30, 1, 16, 8})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(20, 20, 1, 1, 16, 8, 1)},
			))
		})

		It("Should cut a data pointer whose start a search finds at a position that "+
			"an earlier data pointer took", func() {
			root.channel(idx(1))
			// A damaged file holds stamps that do not rise.
			root.file(1, 1, stamps(1, 2, 5, 3, 6, 2, 6, 5, 3, 12))
			root.pointers(1, old{1, 13, 1, 0, 80})
			root.channel(data(telem.Int64T))
			root.file(
				2,
				1,
				telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10).Data,
			)
			root.pointers(2, old{1, 6, 1, 0, 48}, old{6, 13, 1, 48, 40})
			s, _ := read()
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 48, 6)},
			))
			Expect(warned(
				"cut the samples of a data pointer whose stamps an earlier data " +
					"pointer took",
			)).To(Equal([]map[string]any{{
				"key":     uint32(2),
				"channel": "data",
				"file":    "2/1.domain",
				"offset":  uint32(48),
				"bytes":   uint32(40),
				"stamp":   telem.TimeStamp(6).String(),
			}}))
		})

		It("Should end a data piece at its last stamp inside its index pointer, and "+
			"keep the zero inside the index pointer for the check pass", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 0, 4, 5, 6))
			root.pointers(1, old{1, 7, 1, 0, 48})
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			root.pointers(2, old{1, 4, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 6, 1, 0, 0, 48, 6)},
			))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 2, 1, 0, 0, 16, 2)},
			))
			Expect(warned(noStamps)).To(ConsistOf(SatisfyAll(
				HaveKeyWithValue("offset", uint32(16)),
				HaveKeyWithValue("bytes", uint32(8)),
			)))
		})
	})

	Describe("Reads of an old file", func() {
		var logs *observer.ObservedLogs
		BeforeEach(func() {
			var ins alamos.Instrumentation
			ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
			cfg = func() convert.Config {
				return convert.Config{
					Instrumentation: ins,
					FS:              fs,
					Codec:           codec,
					Pointers:        pointers,
				}
			}
		})

		DescribeTable("Should skip a channel directory whose meta.json is invalid, "+
			"and the data keys that it times, as the old layout's Open does",
			func(meta []byte, cause string) {
				root.write("1/meta.json", meta)
				root.file(1, 1, stamps(1, 2, 3))
				root.pointers(1, old{1, 4, 1, 0, 24})
				root.channel(data(telem.Int64T))
				root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
				root.pointers(2, old{1, 4, 1, 0, 24})
				s, chs := read()
				Expect(chs).To(BeEmpty())
				Expect(s.Channels).To(BeEmpty())
				Expect(logs.FilterMessage(
					"skipped a channel directory whose meta.json is invalid",
				).All()).To(ConsistOf(HaveField("Context", SatisfyAll(
					ContainElement(zap.Uint32("key", 1)),
					ContainElement(HaveField(
						"Interface",
						MatchError(ContainSubstring(cause)),
					)),
				))))
				Expect(logs.FilterMessage(
					"skipped a channel directory whose index does not convert",
				).All()).To(ConsistOf(HaveField("Context", SatisfyAll(
					ContainElement(zap.Uint32("key", 2)),
					ContainElement(zap.String("channel", "data")),
					ContainElement(zap.Uint32("index", 1)),
				))))
			},
			Entry("an empty file, which a crash can leave", []byte{}, "decode of"),
			Entry(
				"a channel that does not validate",
				[]byte(`{"key":1,"data_type":"float64","is_index":true,"version":3}`),
				"index channel must be of type timestamp",
			),
			Entry(
				"another key",
				[]byte(`{"key":9,"data_type":"timestamp","is_index":true,"version":3}`),
				"holds key 9",
			),
			Entry(
				"a data type with no type code",
				[]byte(`{"key":1,"data_type":"float128","index":3,"version":3}`),
				"has data type float128, which has no type code",
			),
		)

		It("Should convert a channel that has no index.domain file with no samples, "+
			"and warn with the channel", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			s, chs := read()
			Expect(chs).To(HaveLen(1))
			Expect(s.Channels).To(BeEmpty())
			Expect(logs.FilterMessage(
				"converted a channel with no samples, since it has no index.domain file",
			).All()).To(ConsistOf(HaveField("Context", ConsistOf(
				zap.Uint32("key", 1),
				zap.String("channel", "idx"),
			))))
		})

		It("Should refuse a pointer that holds no whole number of samples", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 20})
			Expect(convert.Read(cfg())).Error().To(MatchError(ContainSubstring(
				"a pointer of key 1 at 0 of 1/1.domain holds 20 bytes, not whole samples",
			)))
		})

		It("Should skip a data key whose index has no channel directory", func() {
			root.channel(data(telem.Int64T))
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3).Data)
			root.pointers(2, old{1, 4, 1, 0, 24})
			s, chs := read()
			Expect(chs).To(BeEmpty())
			Expect(s.Channels).To(BeEmpty())
			Expect(logs.FilterMessage(
				"skipped a channel directory whose index does not convert",
			).All()).To(ConsistOf(HaveField("Context", SatisfyAll(
				ContainElement(zap.Uint32("key", 2)),
				ContainElement(zap.Uint32("index", 1)),
			))))
		})
		const unread = "left an old file unread, with no two agreeing reads in three, " +
			"and converted the channel without its samples"

		It("Should use the bytes of two agreeing reads in three", func() {
			fs = MustSucceed(fault.New(fault.Config{RunKey: 7, ReadCorruptionRate: 1}))
			root = oldRoot{fs: fs}
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 24})
			s, _ := read()
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
		})

		It("Should leave an old data file with no two agreeing reads in three unread, "+
			"convert its channel without its samples, and warn once of each cut", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.file(1, 2, stamps(4, 5, 6))
			root.pointers(1, old{1, 4, 1, 0, 24}, old{4, 7, 2, 0, 24})
			root.channel(data(telem.Int64T))
			// The pointer ends past its file.
			root.file(2, 1, telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data)
			root.pointers(2, old{1, 7, 1, 0, 56})
			fs = unsteadyFS{FS: fs, name: "1/2.domain"}
			p := MustSucceed(convert.Read(cfg()))
			s, chs := p.Snapshot, p.Channels
			Expect(p.Unread).To(Equal([]convert.UnreadFile{{
				Key:       1,
				Name:      "1/2.domain",
				TimeRange: telem.TimeRange{Start: 4, End: 7},
			}}))
			Expect(chs).To(HaveLen(2))
			Expect(s.Limits.Alignments).To(BeEquivalentTo(2))
			Expect(segmentsOf(s.Channels[0])).To(HaveLen(1))
			Expect(pointersOf(s.Channels[0], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(pointersOf(s.Channels[1], 0)).To(Equal(
				[]state.Pointer{ptr(1, 3, 1, 0, 0, 24, 3)},
			))
			Expect(logs.FilterMessage(unread).All()).To(ConsistOf(HaveField(
				"Context",
				ConsistOf(
					zap.Uint32("key", 1),
					zap.String("channel", "idx"),
					zap.String("file", "1/2.domain"),
					zap.Stringer("start", telem.TimeStamp(4)),
					zap.Stringer("end", telem.TimeStamp(7)),
				),
			)))
			Expect(logs.FilterMessageSnippet("ends past its file").All()).To(HaveLen(1))
			Expect(logs.FilterMessageSnippet("no stamps for").All()).To(HaveLen(1))
		})

		It("Should leave an index.domain with no two agreeing reads in three unread, "+
			"and convert its channel with no samples", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 24})
			fs = unsteadyFS{FS: fs, name: "1/index.domain"}
			p := MustSucceed(convert.Read(cfg()))
			Expect(p.Unread).To(Equal(
				[]convert.UnreadFile{{Key: 1, Name: "1/index.domain"}},
			))
			Expect(p.Channels).To(HaveLen(1))
			Expect(p.Snapshot.Channels).To(BeEmpty())
			Expect(logs.FilterMessage(unread).All()).To(ConsistOf(HaveField(
				"Context",
				ContainElement(zap.String("file", "1/index.domain")),
			)))
		})

		It("Should skip a channel directory whose meta.json has no two agreeing reads "+
			"in three", func() {
			root.channel(idx(1))
			root.file(1, 1, stamps(1, 2, 3))
			root.pointers(1, old{1, 4, 1, 0, 24})
			fs = unsteadyFS{FS: fs, name: "1/meta.json"}
			s, chs := read()
			Expect(chs).To(BeEmpty())
			Expect(s.Channels).To(BeEmpty())
			Expect(logs.FilterMessageSnippet("whose meta.json has no two").All()).To(
				ConsistOf(HaveField("Context", ContainElement(zap.Uint32("key", 1)))),
			)
		})
	})

	Describe("Files of an old compaction", func() {
		// writeRoot writes index key 1 with one pointer of three stamps in old file 1,
		// whose bytes are in each named file.
		writeRoot := func(r oldRoot, files map[string][]telem.TimeStamp) {
			GinkgoHelper()
			r.channel(idx(1))
			r.pointers(1, old{
				start: 1 * telem.SecondTS,
				end:   3*telem.SecondTS + 1,
				file:  1,
				size:  24,
			})
			for name, ts := range files {
				r.write(name, stamps(ts...))
			}
		}
		// want returns the snapshot of a root whose old file 1 holds ts.
		want := func(ts ...telem.TimeStamp) *state.Snapshot {
			GinkgoHelper()
			other := xfs.NewMem()
			writeRoot(
				oldRoot{fs: other},
				map[string][]telem.TimeStamp{"1/1.domain": ts},
			)
			return MustSucceed(convert.Read(convert.Config{
				FS:       other,
				Codec:    codec,
				Pointers: pointers,
			})).Snapshot
		}
		ts := []telem.TimeStamp{
			1 * telem.SecondTS,
			2 * telem.SecondTS,
			3 * telem.SecondTS,
		}
		moved := []telem.TimeStamp{
			1*telem.SecondTS + 1,
			2*telem.SecondTS + 1,
			3*telem.SecondTS + 1,
		}

		It("Should read an old data file from the file of its compaction where the "+
			"data file is missing", func() {
			writeRoot(root, map[string][]telem.TimeStamp{"1/1.domain_temp": ts})
			s, _ := read()
			Expect(s).To(Equal(want(ts...)))
		})

		It("Should read the data file where the file of its compaction is beside it, "+
			"as the old layout does", func() {
			writeRoot(root, map[string][]telem.TimeStamp{
				"1/1.domain":      ts,
				"1/1.domain_temp": moved,
				"1/1.domain_gc":   moved,
			})
			s, _ := read()
			Expect(s).To(Equal(want(ts...)))
			Expect(s).ToNot(Equal(want(moved...)))
		})
	})
})

var errExists = errors.New("exists failed")

// existsErrFS fails with err each Exists of on, or of every name when on is empty.
type existsErrFS struct {
	xfs.FS
	err error
	on  string
}

func (f existsErrFS) Exists(name string) (bool, error) {
	if f.on != "" && name != f.on {
		return f.FS.Exists(name)
	}
	return false, f.err
}

var _ = Describe("Skips", func() {
	DescribeTable("Should report whether the old layout's Open skips a directory",
		func(write func(r oldRoot), key uint32, skips bool) {
			fs := xfs.NewMem()
			write(oldRoot{fs: fs})
			Expect(convert.Skips(convert.Config{FS: fs, Codec: codec}, key)).
				To(Equal(skips))
		},
		Entry("with no meta.json", func(r oldRoot) {
			r.file(2, 1, []byte{1, 2, 3, 4})
		}, uint32(2), true),
		Entry("with a meta.json that does not decode", func(r oldRoot) {
			r.write("2/meta.json", nil)
		}, uint32(2), true),
		Entry("of an index", func(r oldRoot) { r.channel(idx(1)) }, uint32(1), false),
		Entry("of a data channel whose index loads", func(r oldRoot) {
			r.channel(idx(1))
			r.channel(data(telem.Float64T))
		}, uint32(2), false),
		Entry("of a data channel whose index has no meta.json", func(r oldRoot) {
			r.channel(data(telem.Float64T))
		}, uint32(2), true),
		Entry("of a data channel whose index is not an index", func(r oldRoot) {
			r.channel(channel.Channel{Key: 1, DataType: telem.Float64T, Index: 3})
			r.channel(data(telem.Float64T))
		}, uint32(2), true),
		Entry("of a virtual channel", func(r oldRoot) {
			r.channel(channel.Channel{Key: 2, DataType: telem.StringT, Virtual: true})
		}, uint32(2), false),
		// Before version 3, a virtual channel could carry the index flag, and older
		// files hold the Go field names.
		Entry("of an old virtual channel with the index flag", func(r oldRoot) {
			r.write("2/meta.json", []byte(`{"key":2,"data_type":"timestamp",`+
				`"IsIndex":true,"Virtual":true,"version":2}`))
		}, uint32(2), false),
		Entry("of an old index with Go field names", func(r oldRoot) {
			r.write("2/meta.json", []byte(`{"key":2,"data_type":"timestamp",`+
				`"IsIndex":true,"Virtual":false,"version":1}`))
		}, uint32(2), false),
		// Before version 2, a data channel could store a rate in place of a clock.
		Entry("of a data channel with a rate, before version 2", func(r oldRoot) {
			r.write("2/meta.json", []byte(`{"key":2,"data_type":"uint32","rate":2,`+
				`"index":0,"version":1}`))
		}, uint32(2), false),
		Entry("of a data channel with no clock, at version 2", func(r oldRoot) {
			r.write("2/meta.json", []byte(`{"key":2,"data_type":"uint32",`+
				`"index":0,"version":2}`))
		}, uint32(2), true),
	)

	It("Should return the error of a meta.json that it cannot read", func() {
		fs := xfs.NewMem()
		oldRoot{fs: fs}.channel(idx(1))
		failing := existsErrFS{FS: fs, err: errExists}
		Expect(convert.Skips(convert.Config{FS: failing, Codec: codec}, 1)).
			Error().To(MatchError(errExists))
	})
})
