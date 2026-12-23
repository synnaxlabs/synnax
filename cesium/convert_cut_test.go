// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// oldPointer is a pointer of an old index.domain file.
type oldPointer struct {
	file         uint16
	offset, size int64
}

// newestPointer returns the pointer with the latest start in the index.domain file of
// key.
func newestPointer(fs xfs.FS, key cesium.ChannelKey) oldPointer {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, fmt.Sprintf("%d/index.domain", key)))
	var (
		p     oldPointer
		start uint64
	)
	for i := 0; i+26 <= len(b); i += 26 {
		if s := binary.LittleEndian.Uint64(b[i:]); i == 0 || s > start {
			start = s
			p = oldPointer{
				file:   binary.LittleEndian.Uint16(b[i+16:]),
				offset: int64(binary.LittleEndian.Uint32(b[i+18:])),
				size:   int64(binary.LittleEndian.Uint32(b[i+22:])),
			}
		}
	}
	return p
}

// truncate cuts the file name of fs to size.
func truncate(fs xfs.FS, name string, size int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDWR))
	Expect(f.Truncate(size)).To(Succeed())
	Expect(f.Close()).To(Succeed())
}

// zero writes n zeros at off of the file name of fs.
func zero(fs xfs.FS, name string, off, n int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDWR))
	MustSucceed(f.WriteAt(make([]byte, n), off))
	Expect(f.Close()).To(Succeed())
}

// oldFiles returns the bytes of each file in a channel directory of fs.
func oldFiles(fs xfs.FS) (map[string][]byte, error) {
	files := make(map[string][]byte)
	dirs, err := fs.List("")
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if _, err = strconv.ParseUint(dir.Name(), 10, 32); err != nil || !dir.IsDir() {
			continue
		}
		infos, err := fs.List(dir.Name())
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			name := path.Join(dir.Name(), info.Name())
			if files[name], err = xfs.ReadFile(fs, name); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

// sameOld returns an error when a file of before differs in fs.
func sameOld(fs xfs.FS, before map[string][]byte) error {
	after, err := oldFiles(fs)
	if err != nil {
		return err
	}
	for name, b := range before {
		if !bytes.Equal(after[name], b) {
			return errors.Newf("old file %s changed", name)
		}
	}
	return nil
}

// dataOf returns the bytes of each of keys that a read of db returns.
func dataOf(
	ctx context.Context,
	db *cesium.DB,
	keys []cesium.ChannelKey,
) (map[cesium.ChannelKey][]byte, error) {
	fr, err := db.Read(ctx, telem.TimeRangeMax, keys...)
	if err != nil {
		return nil, err
	}
	data := make(map[cesium.ChannelKey][]byte, len(keys))
	for _, key := range keys {
		data[key] = []byte{}
		for _, series := range fr.Get(key).Series {
			data[key] = append(data[key], series.Data...)
		}
	}
	return data, nil
}

// takeCrashes returns an FS over disk that takes a crash image of disk at each change
// of its files, as eventFS calls onEvent, and checks the image with check. stop ends
// the takes and returns the number of images and a line for each image that check
// failed.
func takeCrashes(
	disk *fault.FS,
	check func(image *fault.FS) error,
) (fs xfs.FS, stop func() (int, []string)) {
	var (
		mu       sync.Mutex
		taking   = true
		images   int
		failures []string
	)
	take := func() {
		mu.Lock()
		defer mu.Unlock()
		if !taking {
			return
		}
		image, err := disk.Crash(fault.CrashConfig{
			RunKey:            uint64(images),
			EntrySurvivalRate: 0.5,
			DataSurvivalRate:  0.5,
		})
		if err == nil {
			err = check(image)
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("image %d: %v", images, err))
		}
		images++
	}
	return eventFS{FS: disk, onEvent: take}, func() (int, []string) {
		mu.Lock()
		defer mu.Unlock()
		taking = false
		return images, failures
	}
}

// eventFS calls onEvent after each call that changes the files of its root: a create, a
// write, a truncate, a sync, a remove, a rename, or a directory sync.
type eventFS struct {
	xfs.FS
	onEvent func()
}

func (e eventFS) Open(name string, flag int) (xfs.File, error) {
	f, err := e.FS.Open(name, flag)
	if flag&os.O_CREATE != 0 {
		e.onEvent()
	}
	if err != nil {
		return nil, err
	}
	return eventFile{File: f, onEvent: e.onEvent}, nil
}

// Sub returns e for the root, which Open takes, so that e sees every call.
func (e eventFS) Sub(name string) (xfs.FS, error) {
	if name == "" {
		return e, nil
	}
	sub, err := e.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return eventFS{FS: sub, onEvent: e.onEvent}, nil
}

func (e eventFS) Remove(name string) error {
	defer e.onEvent()
	return e.FS.Remove(name)
}

func (e eventFS) Rename(oldPath, newPath string) error {
	defer e.onEvent()
	return e.FS.Rename(oldPath, newPath)
}

func (e eventFS) SyncDir(name string) error {
	defer e.onEvent()
	return e.FS.SyncDir(name)
}

type eventFile struct {
	xfs.File
	onEvent func()
}

func (f eventFile) Write(p []byte) (int, error) {
	defer f.onEvent()
	return f.File.Write(p)
}

func (f eventFile) WriteAt(p []byte, off int64) (int, error) {
	defer f.onEvent()
	return f.File.WriteAt(p, off)
}

func (f eventFile) Truncate(size int64) error {
	defer f.onEvent()
	return f.File.Truncate(size)
}

func (f eventFile) Sync() error {
	defer f.onEvent()
	return f.File.Sync()
}

var _ = Describe("Conversion of old files that a power loss cut short", func() {
	const (
		idx      cesium.ChannelKey = 1
		i32      cesium.ChannelKey = 2
		str      cesium.ChannelKey = 3
		n                          = 40
		pastFile                   = "cut a pointer that ends past its file to the whole " +
			"samples inside it"
		noStamps = "cut the samples of a data pointer that its index has no stamps " +
			"for"
		indexCut = "cut a pointer of an index after its last stamp that rises inside " +
			"its time range"
	)
	var (
		keys   = []cesium.ChannelKey{idx, i32, str}
		disk   *fault.FS
		stamps []telem.TimeStamp
		ints   []int32
		strs   []string
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		stamps, ints, strs = make([]telem.TimeStamp, n), make([]int32, n), make(
			[]string,
			n,
		)
		for i := range n {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			ints[i] = int32(i + 1)
			strs[i] = strings.Repeat("x", i%7+1)
		}
		// Each commit of 5 samples has its own pointer and data file, as small files
		// of the old layout roll each key over at its own commits.
		oldKey := func(ch oldlayout.Channel, data func(c int) telem.Series) oldlayout.Key {
			ch.Version = 3
			k := oldlayout.Key{Channel: ch, Files: map[uint16][]byte{}}
			for c := 0; c < n; c += 5 {
				file, b := uint16(c/5+1), data(c).Data
				k.Files[file] = b
				k.Pointers = append(k.Pointers, oldlayout.Pointer{
					TimeRange: stamps[c].Range(stamps[c+4] + 1),
					File:      file,
					Size:      uint32(len(b)),
				})
				k.Counter = uint32(file)
			}
			return k
		}
		Expect(oldlayout.Write(
			disk,
			oldKey(
				oldlayout.Channel{
					Key:      idx,
					Index:    idx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				func(c int) telem.Series { return telem.NewSeries(stamps[c : c+5]) },
			),
			oldKey(
				oldlayout.Channel{Key: i32, Index: idx, DataType: telem.Int32T},
				func(c int) telem.Series { return telem.NewSeries(ints[c : c+5]) },
			),
			oldKey(
				oldlayout.Channel{Key: str, Index: idx, DataType: telem.StringT},
				func(c int) telem.Series { return telem.NewSeries(strs[c : c+5]) },
			),
		)).To(Succeed())
		// The cuts below need more stamps and samples in each newest pointer than they
		// cut.
		Expect(newestPointer(disk, idx).size / 8).To(BeNumerically(">", 2))
		Expect(newestPointer(disk, i32).size / 4).To(BeNumerically(">", 3))
	})

	// expected returns the bytes of each key that a read returns when it lost the last
	// lost[key] samples.
	expected := func(lost map[cesium.ChannelKey]int) map[cesium.ChannelKey][]byte {
		return map[cesium.ChannelKey][]byte{
			idx: telem.NewSeries(stamps[:n-lost[idx]]).Data,
			i32: telem.NewSeries(ints[:n-lost[i32]]).Data,
			str: telem.NewSeries(strs[:n-lost[str]]).Data,
		}
	}
	// file returns the name of the old file of the newest pointer of key.
	file := func(key cesium.ChannelKey) (string, oldPointer) {
		p := newestPointer(disk, key)
		return fmt.Sprintf("%d/%d.domain", key, p.file), p
	}

	DescribeTable("Should read the whole samples that the cut files keep, and log "+
		"each cut", func(
		ctx SpecContext,
		cut func(),
		lost map[cesium.ChannelKey]int,
		cuts map[string]int,
	) {
		cut()
		disk.Writeback()
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		db, closeDB := openConverted(ctx, disk, cesium.WithInstrumentation(ins))
		Expect(bytesOf(ctx, db, keys)).To(Equal(expected(lost)))
		closeDB()
		for msg, count := range cuts {
			Expect(logs.FilterMessage(msg).Len()).To(Equal(count), msg)
		}
	},
		Entry("the end of the newest file of a fixed type", func() {
			name, p := file(i32)
			truncate(disk, name, p.offset+p.size-2*4)
		}, map[cesium.ChannelKey]int{i32: 2}, map[string]int{pastFile: 1}),
		Entry("zeros at the end of the newest index pointer", func() {
			name, p := file(idx)
			zero(disk, name, p.offset+p.size-2*8, 2*8)
		},
			map[cesium.ChannelKey]int{idx: 2, i32: 2, str: 2},
			map[string]int{indexCut: 1, noStamps: 2},
		),
		Entry("the end of the newest index file", func() {
			name, p := file(idx)
			truncate(disk, name, p.offset+p.size-2*8)
		},
			map[cesium.ChannelKey]int{idx: 2, i32: 2, str: 2},
			map[string]int{pastFile: 1, noStamps: 2},
		),
		Entry("the end of the newest file of a variable type, inside a sample", func() {
			name, p := file(str)
			truncate(disk, name, p.offset+p.size-1)
		}, map[cesium.ChannelKey]int{str: 1}, map[string]int{pastFile: 1}),
	)

	It("Should convert with the same cuts after a crash at each event of the first "+
		"open, and change no old file", func(ctx SpecContext) {
		name, p := file(i32)
		truncate(disk, name, p.offset+p.size-3*4)
		name, p = file(idx)
		zero(disk, name, p.offset+p.size-2*8, 2*8)
		disk.Writeback()
		want := expected(map[cesium.ChannelKey]int{idx: 2, i32: 3, str: 2})
		before := MustSucceed(oldFiles(disk))
		// check opens image, a crash image of the first open, on a goroutine of that
		// open, so it returns errors and asserts nothing.
		check := func(image *fault.FS) error {
			// The spec can end while a check runs, and GoRun panics off the Ginkgo
			// goroutine once its context ends, so a check ignores that end.
			ctx := context.WithoutCancel(ctx)
			if err := sameOld(image, before); err != nil {
				return err
			}
			db, err := cesium.Open(
				ctx,
				"",
				cesium.WithFS(image), heldIdentity(image),
				cesium.WithLogFileSize(minLogFileSize),
			)
			if err != nil {
				return err
			}
			stop := GoRun(ctx, db.Run)
			data, err := dataOf(ctx, db, keys)
			if err = errors.Join(err, stop(), db.Close(ctx)); err != nil {
				return err
			}
			if !maps.EqualFunc(data, want, bytes.Equal) {
				return errors.New("the read differs from the cut samples")
			}
			return sameOld(image, before)
		}
		crashFS, stopCrashes := takeCrashes(disk, check)
		db, closeDB := openConverted(ctx, crashFS)
		images, failures := stopCrashes()
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
		Expect(images).To(BeNumerically(">", 10))
		Expect(failures).To(BeEmpty())
		Expect(sameOld(disk, before)).To(Succeed())
	})

	It("Should make the old files durable before the conversion commits", func(
		ctx SpecContext,
	) {
		// The old layout syncs no data file, so a crash here loses their samples.
		lost := MustSucceed(disk.Crash(fault.CrashConfig{}))
		name, p := file(i32)
		if MustSucceed(lost.Exists(name)) {
			Expect(MustSucceed(lost.Stat(name)).Size()).
				To(BeNumerically("<", p.offset+p.size))
		}
		db, _ := openConverted(ctx, disk)
		Expect(bytesOf(ctx, db, keys)).To(Equal(expected(nil)))
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		db, _ = openConverted(ctx, image)
		Expect(bytesOf(ctx, db, keys)).To(Equal(expected(nil)))
	})

	Describe("With a channel delete that a crash cut short", func() {
		// crashed returns the disk of a crash after the old layout deleted each of
		// deleted, one batch of its delete intents each, and before it removed any of
		// their files.
		crashed := func(deleted ...cesium.ChannelKey) *fault.FS {
			GinkgoHelper()
			// Each batch holds an 8 byte header and one 8 byte record.
			intents := make([]byte, 0, 16*len(deleted))
			for _, key := range deleted {
				intents = append(intents, oldIntentBatch(len(intents), key)...)
			}
			f := MustSucceed(disk.Open("delete-intents", os.O_CREATE|os.O_RDWR))
			MustSucceed(f.Write(intents))
			Expect(f.Close()).To(Succeed())
			disk.Writeback()
			return disk
		}

		It("Should finish the delete and keep the other channels", func(
			ctx SpecContext,
		) {
			image := crashed(i32)
			db, _ := openConverted(ctx, image)
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", i32),
				HaveField("Deleted", false),
			)))
			want := expected(nil)
			delete(want, i32)
			Expect(bytesOf(ctx, db, []cesium.ChannelKey{idx, str})).To(Equal(want))
			Eventually(image.Exists).WithArguments(channelKeyToPath(i32)).
				Should(BeFalse())
		})

		It("Should report a damaged delete, keep its channel, and finish the one "+
			"after it", func(ctx SpecContext) {
			image := crashed(str, i32)
			// The checksum of the first delete is bytes 4 to 7 of the file.
			zero(image, "delete-intents", 4, 4)
			errs := make(chan error, 10)
			db, _ := openConverted(
				ctx,
				image,
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			Eventually(errs).Should(Receive(MatchError(cesium.ErrDeletesDamaged)))
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", i32),
				HaveField("Deleted", false),
			)))
			want := expected(nil)
			delete(want, i32)
			Expect(bytesOf(ctx, db, []cesium.ChannelKey{idx, str})).To(Equal(want))
		})
	})
})
