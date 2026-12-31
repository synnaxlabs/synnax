// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"context"
	"io"
	"os"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// wide returns a snapshot of keys keys, each with perKey sealed segments, so that its
// part spans more than one chunk.
func wide(keys, perKey int) *state.Snapshot {
	s := &state.Snapshot{}
	id := uint64(0)
	for k := range keys {
		key := uint32(k + 1)
		segs := make([]state.Segment, 0, perKey)
		for range perKey {
			id++
			seg := sealed(id, telem.TimeStamp(id))
			seg.Clock = key
			segs = append(segs, seg)
		}
		s.Channels = append(s.Channels, state.NewChannel(key, segs...))
	}
	s.Limits = state.Limits{Segments: id + 1, Alignments: id + 1}
	return s
}

// long returns a state of one key with a sealed segment for each of counts, which gives
// the count of its pointers.
func long(counts ...int) *state.Snapshot {
	segs := make([]state.Segment, len(counts))
	at := telem.TimeStamp(0)
	for i, count := range counts {
		segs[i] = sealed(uint64(i+1), at)
		ptrs := make([]state.Pointer, count)
		for j := range ptrs {
			ptrs[j] = state.Pointer{
				First:     at,
				Last:      at,
				Alignment: telem.NewAlignment(uint32(i+1), uint32(j)),
				Offset:    uint32(8 * j),
				Length:    8,
				Samples:   1,
			}
			at++
		}
		segs[i].Clock, segs[i].Length = 1, uint32(8*count)
		segs[i].Pointers = state.NewPointers(ptrs...)
	}
	next := uint64(len(counts) + 1)
	return &state.Snapshot{
		Limits:   state.Limits{Segments: next, Alignments: next},
		Channels: []*state.Channel{state.NewChannel(1, segs...)},
	}
}

// records returns the segment records of ch.
func records(ch *state.Channel) []state.Segment {
	var out []state.Segment
	for seg := range ch.All() {
		out = append(out, *seg)
	}
	return out
}

// flip changes one byte at off of the file name in fs.
func flip(fs xfs.FS, name string, off int64) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(name, os.O_RDWR))
	b := make([]byte, 1)
	MustSucceed(f.ReadAt(b, off))
	b[0] ^= 0xFF
	MustSucceed(f.WriteAt(b, off))
	Expect(f.Close()).To(Succeed())
}

var _ = Describe("Part cache", func() {
	var (
		files   *fstestutil.FaultyFS
		fs      *opFS
		c       *checkpoint.Owner
		mu      sync.Mutex
		tags    [][]state.Tag
		dropped [][]uint64
		heads   map[uint64][]state.Part
	)
	open := func(size int, onFailed func(uint64, error)) {
		GinkgoHelper()
		c = MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   onFailed,
			Executor:   goExec,
			PartSize:   1,
			CacheSize:  size,
			OnParted: func(
				generation uint64,
				t []state.Tag,
				_ []state.PartRange,
				parts []state.Part,
				_ []state.Kill,
				d []uint64,
			) {
				mu.Lock()
				defer mu.Unlock()
				tags, dropped = append(tags, t), append(dropped, d)
				heads[generation] = parts
			},
		}))
		start(c)
	}
	BeforeEach(func() {
		files = fstestutil.WrapFaultyFS(xfs.NewMem())
		fs, tags, dropped = newOpFS(files), nil, nil
		heads = map[uint64][]state.Part{}
	})
	switchTo := func(generation uint64, s *state.Snapshot) {
		GinkgoHelper()
		c.Head(generation, s)
		Eventually(func() error { return readErr(fs, generation) }).Should(Succeed())
		Eventually(func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(tags)
		}).Should(BeNumerically(">=", int(generation-1)))
	}
	// handed returns the tags that the switch to generation handed over.
	handed := func(generation uint64) []state.Tag {
		GinkgoHelper()
		mu.Lock()
		defer mu.Unlock()
		return tags[generation-2]
	}
	// droppedBy returns the parts that the switch to generation dropped.
	droppedBy := func(generation uint64) []uint64 {
		GinkgoHelper()
		mu.Lock()
		defer mu.Unlock()
		return dropped[generation-2]
	}

	// read returns the live records of key in the part of the head of generation, with
	// kills, that reach a stamp. It reads them through the cache.
	read := func(
		generation, part uint64,
		key uint32,
		kills ...state.Kill,
	) ([]state.Segment, error) {
		mu.Lock()
		parts := heads[generation]
		mu.Unlock()
		ch := state.NewChannel(key)
		ch.Parts, ch.Oldest, ch.Newest, ch.Kills = parts, part, part, kills
		var p state.Preload
		if _, err := c.Cache().Reaching(
			&p,
			ch,
			telem.TimeStampMin,
			telem.TimeStampMax,
			false,
		); err != nil {
			return nil, err
		}
		for i := range p.Segments {
			p.Segments[i].Part = 0
		}
		return p.Segments, nil
	}
	ids := func(segs []state.Segment) []uint64 {
		out := make([]uint64, len(segs))
		for i, s := range segs {
			out[i] = s.ID
		}
		return out
	}

	for name, makeFS := range fstestutil.FileSystems {
		Context("Single chunk on "+name, func() {
			BeforeEach(func() {
				fs = newOpFS(makeFS())
				open(0, noFailure)
				switchTo(2, wide(2, 1))
			})

			It("Should retry only the regions that fail their check", func() {
				end := int64(len(fileBytes(fs, partFile)) - 1)
				for _, off := range []int64{0, bodyStart, end} {
					fs.Flip(off, 1)
				}
				fs.Flip(bodyStart-1, 0)
				Expect(read(2, 1, 2)).To(HaveLen(1))
				Expect(fs.Reads(bodyStart - 1)).To(Equal(1))
				for _, off := range []int64{0, bodyStart, end} {
					Expect(fs.Reads(off)).To(Equal(2))
				}
			})

			DescribeTable("Should reject a length different from the head",
				func(delta int64) {
					b := fileBytes(fs, partFile)
					f := MustSucceed(fs.Open(partFile, os.O_RDWR))
					Expect(f.Truncate(int64(len(b)) + delta)).To(Succeed())
					Expect(f.Close()).To(Succeed())
					Expect(read(2, 1, 1)).Error().To(
						MatchError(place.ErrCorrupt),
					)
				},
				Entry("one byte short", int64(-1)),
				Entry("one byte too long", int64(1)),
			)

			It("Should preserve a read failure joined to EOF on the head", func() {
				fs.mu.Lock()
				fs.onRead = func(name string, _ int64, _ int, err error) error {
					if name == checkpoint.Name(2) {
						return errors.Join(io.EOF, errRead)
					}
					return err
				}
				fs.mu.Unlock()
				Expect(readErr(fs, 2)).To(MatchError(errRead))
			})

			It("Should return a read failure joined to EOF without caching it", func() {
				fs.mu.Lock()
				fs.onRead = func(name string, _ int64, _ int, err error) error {
					if name == partFile && errors.Is(err, io.EOF) {
						return errors.Join(err, errRead)
					}
					return err
				}
				fs.mu.Unlock()
				Expect(read(2, 1, 1)).Error().To(MatchError(errRead))
				fs.mu.Lock()
				fs.onRead = nil
				fs.mu.Unlock()
				Expect(read(2, 1, 1)).To(HaveLen(1))
			})
		})
	}

	Context("With the default budget", func() {
		BeforeEach(func() { open(0, noFailure) })

		It("Should read the records of each key of a part that spans chunks", func() {
			s := wide(300, 10)
			switchTo(2, s)
			for _, ch := range s.Channels {
				Expect(read(2, 1, ch.Key)).To(Equal(records(ch)))
			}
		})

		It("Should return no records for a key that the part does not hold", func() {
			switchTo(2, wide(3, 2))
			Expect(read(2, 1, 99)).To(BeEmpty())
		})

		It(
			"Should give the same records from the cache after the file is gone",
			func() {
				switchTo(2, wide(3, 2))
				first := MustSucceed(read(2, 1, 2))
				Expect(fs.Remove(partFile)).To(Succeed())
				Expect(read(2, 1, 2)).To(Equal(first))
			},
		)

		It("Should check a single chunk once for all keys after the first read fails",
			func() {
				s := wide(3, 2)
				switchTo(2, s)
				fs.Flip(bodyStart, 1)
				for _, ch := range s.Channels[:2] {
					Expect(read(2, 1, ch.Key)).To(Equal(records(ch)))
				}
				Expect(fs.Reads(bodyStart)).To(Equal(2))
				Expect(fs.Remove(partFile)).To(Succeed())
				Expect(read(2, 1, 3)).To(Equal(records(s.Channels[2])))
				c.Cache().Forget(1)
				Expect(read(2, 1, 1)).Error().To(
					MatchError(ContainSubstring("not one that the cache names")),
				)
			})

		It("Should read a single chunk again after two failed checks", func() {
			s := wide(2, 1)
			switchTo(2, s)
			fs.Flip(bodyStart, 2)
			Expect(read(2, 1, 1)).Error().To(MatchError(place.ErrCorrupt))
			Expect(read(2, 1, 1)).To(Equal(records(s.Channels[0])))
			Expect(fs.Reads(bodyStart)).To(Equal(3))
		})

		DescribeTable(
			"Should try a failed open of a part a second time, when the part",
			func(s *state.Snapshot) {
				switchTo(2, s)
				fs.failOpens = 2
				Expect(read(2, 1, 1)).Error().To(SatisfyAll(
					MatchError(checkpoint.ErrPartReadFailed), MatchError(errRead),
				))
				fs.failOpens = 1
				Expect(read(2, 1, 1)).To(Equal(records(s.Channels[0])))
				Expect(fs.failOpens).To(BeZero())
			},
			Entry("fits in a chunk", wide(3, 2)),
			Entry("spans chunks", wide(300, 10)),
		)

		It("Should not cache a part forgotten during a read", func() {
			switchTo(2, wide(1, 2))
			fs.mu.Lock()
			fs.onRead = func(name string, off int64, n int, err error) error {
				if name == partFile && off <= bodyStart && off+int64(n) > bodyStart {
					c.Cache().Forget(1)
				}
				return err
			}
			fs.mu.Unlock()
			Expect(read(2, 1, 1)).To(HaveLen(2))
			Expect(read(2, 1, 1)).Error().To(
				MatchError(ContainSubstring("not one that the cache names")),
			)
		})

		It("Should keep every pointer of one part when it reads another", func() {
			a, b := sealed(1, 10), sealed(2, 20)
			first := a.Pointers.At(0)
			second := first
			second.First, second.Last, second.Offset = 12, 12, first.Length
			second.Alignment = first.Alignment.AddSamples(1)
			a.Length += second.Length
			a.Pointers = state.NewPointers(first, second)
			switchTo(2, withSealed(a))
			held := MustSucceed(read(2, 1, 5))
			switchTo(3, withSealed(a, b))
			Expect(read(3, 2, 5)).To(Equal([]state.Segment{b}))
			Expect(held).To(Equal([]state.Segment{a}))
			Expect(read(2, 1, 5)).To(Equal(held))
		})

		It("Should serve the same key to concurrent readers of one part", func() {
			s := wide(1, 4)
			switchTo(2, s)
			want := records(s.Channels[0])
			start := make(chan struct{})
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					defer GinkgoRecover()
					<-start
					Expect(read(2, 1, 1)).To(Equal(want))
				})
			}
			close(start)
			wg.Wait()
			c.Cache().Forget(1)
			Expect(read(2, 1, 1)).Error().To(
				MatchError(ContainSubstring("not one that the cache names")),
			)
		})

		It("Should read a chunk again when its first read fails its check", func() {
			s := wide(300, 10)
			switchTo(2, s)
			fs.Flip(bodyStart+chunkSize+100, 1)
			for _, ch := range s.Channels {
				Expect(read(2, 1, ch.Key)).To(Equal(records(ch)))
			}
			Expect(fs.Reads(bodyStart + chunkSize + 100)).To(BeNumerically(">=", 2))
		})

		It("Should refuse the records in a chunk that fails its check twice", func() {
			s := wide(300, 10)
			switchTo(2, s)
			// Chunk 2 holds pointer records of later keys, and none of key 1.
			flip(fs, partFile, bodyStart+2*chunkSize+100)
			Expect(read(2, 1, 1)).To(HaveLen(10))
			var failed error
			for _, ch := range s.Channels {
				if got, err := read(2, 1, ch.Key); err != nil {
					Expect(got).To(BeNil())
					failed = err
					break
				}
			}
			Expect(failed).To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("fails its check")),
			))
		})

		It("Should refuse a part that no head names", func() {
			switchTo(2, wide(3, 2))
			Expect(read(2, 2, 1)).Error().To(
				MatchError(ContainSubstring("which its head does not name")),
			)
		})

		It("Should refuse a part that is not the one that the head names", func() {
			switchTo(2, wide(3, 2))
			other := newOpFS(xfs.NewMem())
			o := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         other,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   noFailure,
				Executor:   goExec,
				PartSize:   1,
			}))
			start(o)
			o.Head(2, wide(4, 2))
			Eventually(func() error { return readErr(other, 2) }).Should(Succeed())
			Expect(fs.Remove(partFile)).To(Succeed())
			f := MustSucceed(fs.Open(partFile, os.O_CREATE|os.O_RDWR))
			MustSucceed(f.WriteAt(fileBytes(other, partFile), 0))
			Expect(f.Close()).To(Succeed())
			Expect(read(2, 1, 1)).Error().To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("not the part that its head names")),
			))
		})

		It("Should hand over a part that a switch drops from both of the last two "+
			"heads, and read it until it is forgotten", func() {
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
			// Two of the three records are dead, so the part is written again.
			switchTo(3, withKills(withSealed(sealed(1, 10)), 2, 2, 3))
			Expect(read(2, 1, 5)).To(HaveLen(3))
			Expect(read(3, 2, 5)).To(HaveLen(1))
			switchTo(4, withSealed(sealed(1, 10)))
			Expect(droppedBy(4)).To(Equal([]uint64{1}))
			Expect(fs.Exists(partFile)).To(BeTrue())
			Expect(read(2, 1, 5)).To(HaveLen(3))
			c.Cache().Forget(1)
			Expect(read(2, 1, 5)).Error().To(
				MatchError(ContainSubstring("part 1 is not one that the cache names")),
			)
			Expect(read(4, 2, 5)).To(HaveLen(1))
		})

		It("Should read a part with the dead marks of the head that a read loads, "+
			"which a later switch does not change", func() {
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
			// One of the three records is dead, so head 3 keeps part 1.
			switchTo(3, withKills(withSealed(sealed(1, 10), sealed(3, 30)), 2, 2))
			// Two are dead, so head 4 writes the live record to part 2.
			switchTo(4, withKills(withSealed(sealed(1, 10)), 3, 3))
			Expect(droppedBy(4)).To(BeEmpty())
			Expect(ids(MustSucceed(read(2, 1, 5)))).To(Equal([]uint64{1, 2, 3}))
			Expect(ids(MustSucceed(read(3, 1, 5)))).To(Equal([]uint64{1, 3}))
			Expect(ids(MustSucceed(read(4, 2, 5)))).To(Equal([]uint64{1}))
		})

		It("Should apply dead marks and kills to the second key of a cached part",
			func() {
				switchTo(2, wide(2, 2))
				Expect(ids(MustSucceed(read(2, 1, 1)))).To(Equal([]uint64{1, 2}))
				s := wide(2, 2)
				s.Channels[1] = state.NewChannel(2, records(s.Channels[1])[1])
				s.Kills = []state.Kill{{Key: 2, Segment: 3, Generation: 2}}
				switchTo(3, s)
				ch := state.NewChannel(2)
				ch.Parts, ch.Oldest, ch.Newest = heads[3], 1, 1
				ch.Kills = []state.Kill{{Key: 2, Segment: 4, Generation: 1}}
				Expect(
					ids(MustSucceed(read(3, 1, 2, ch.Kills...))),
				).To(Equal([]uint64{4}))
				w := MustSucceed(c.Cache().Window(ch, 3, 4))
				m := checkpoint.Merge{Channel: ch, Window: w}
				Expect(MustBeOK(m.SeekGE(3)).Segment.ID).To(BeEquivalentTo(4))

				ch.Kills = []state.Kill{{Key: 2, Segment: 4, Generation: 2}}
				Expect(MustSucceed(read(3, 1, 2, ch.Kills...))).To(BeEmpty())
				m.Window = MustSucceed(c.Cache().Window(ch, 3, 4))
				_, ok := m.SeekGE(3)
				Expect(ok).To(BeFalse())
			})

		It("Should leave out a record that a kill of the generation of its part or a "+
			"later one names", func() {
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
			kill := func(segment, generation uint64) state.Kill {
				return state.Kill{Key: 5, Segment: segment, Generation: generation}
			}
			Expect(ids(MustSucceed(read(2, 1, 5, kill(2, 2), kill(3, 3))))).
				To(Equal([]uint64{1}))
			// Part 1 holds the state at switch 2, after each change of log 1.
			Expect(ids(MustSucceed(read(2, 1, 5, kill(2, 1))))).
				To(Equal([]uint64{1, 2, 3}))
		})

		It("Should keep the parts of the older head that clean keeps when the last "+
			"head is refused, until a later head can stand in for it", func() {
			create := func(name string) {
				GinkgoHelper()
				Expect(MustSucceed(fs.Open(name, os.O_CREATE|os.O_RDWR)).Close()).
					To(Succeed())
			}
			// Clean keeps an older head only while the logs from it on are there.
			for g := uint64(2); g <= 4; g++ {
				create(log.Name(g))
			}
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
			switchTo(3, withKills(withSealed(sealed(1, 10)), 2, 2, 3))
			// A head that Read refuses leaves head 2 as the one that recovery opens.
			Expect(fs.Remove(checkpoint.Name(3))).To(Succeed())
			create(checkpoint.Name(3))
			switchTo(4, withSealed(sealed(1, 10)))
			Expect(droppedBy(4)).To(BeEmpty())
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			loadParts(fs, h, s)
			switchTo(5, withSealed(sealed(1, 10)))
			Expect(droppedBy(5)).To(Equal([]uint64{1}))
		})

		It("Should hand over a tag for each record that a switch wrote to a part",
			func() {
				one, two, three := sealed(1, 10), sealed(2, 20), sealed(3, 30)
				switchTo(2, withSealed(one, two, three))
				Expect(handed(2)).To(Equal([]state.Tag{
					{Part: 1, Segment: one},
					{Part: 1, Segment: two},
					{Part: 1, Segment: three},
				}))
				switchTo(3, withSealed(one, two, three))
				Expect(handed(3)).To(BeEmpty())
				switchTo(4, withKills(withSealed(one), 3, 2, 3))
				Expect(handed(4)).To(Equal([]state.Tag{{Part: 2, Segment: one}}))
			})
	})

	Context("With reads of the part file that fail", func() {
		BeforeEach(func() { open(0, noFailure) })
		// failFirst fails the first n reads at each offset of the part file with
		// failure, and returns the number of reads at an offset.
		failFirst := func(n int, failure error) func(off int64) int {
			var readsMu sync.Mutex
			reads := map[int64]int{}
			fs.mu.Lock()
			defer fs.mu.Unlock()
			fs.onRead = func(name string, off int64, _ int, err error) error {
				if name != partFile {
					return err
				}
				readsMu.Lock()
				defer readsMu.Unlock()
				reads[off]++
				if reads[off] <= n {
					return failure
				}
				return err
			}
			return func(off int64) int {
				readsMu.Lock()
				defer readsMu.Unlock()
				return reads[off]
			}
		}
		reached := func(key uint32) ([]state.Segment, error) { return read(2, 1, key) }
		// scanned returns the records of key that Scan yields for part 1 of head 2.
		scanned := func(key uint32) ([]state.Segment, error) {
			mu.Lock()
			hp := heads[2][0]
			mu.Unlock()
			var out []state.Segment
			if err := c.Cache().Scan(
				hp,
				func(k uint32) ([]state.Kill, bool) { return nil, k == key },
				func(_ uint32, seg state.Segment) {
					seg.Part = 0
					out = append(out, seg)
				},
			); err != nil {
				return nil, err
			}
			return out, nil
		}

		DescribeTable("Should read the records when the first read of each range fails",
			func(s *state.Snapshot, get func(uint32) ([]state.Segment, error)) {
				switchTo(2, s)
				reads := failFirst(1, errRead)
				Expect(get(2)).To(Equal(records(s.Channels[1])))
				Expect(reads(0)).To(Equal(2))
			},
			Entry("a packed part", wide(2, 1), reached),
			Entry("a part that spans chunks", wide(300, 10), reached),
			Entry("a scan of the part", wide(300, 10), scanned),
		)

		DescribeTable("Should return the read error when both reads of a range fail",
			func(
				s *state.Snapshot,
				get func(uint32) ([]state.Segment, error),
				failure error,
			) {
				switchTo(2, s)
				reads := failFirst(2, failure)
				Expect(get(2)).Error().To(SatisfyAll(
					MatchError(checkpoint.ErrPartReadFailed),
					MatchError(failure),
					Not(MatchError(place.ErrCorrupt)),
				))
				Expect(reads(0)).To(Equal(2))
				Eventually(files.OpenFiles).Should(BeZero())
			},
			Entry("a packed part", wide(2, 1), reached, errRead),
			Entry("a part that spans chunks", wide(300, 10), reached, errRead),
			Entry("a scan of the part", wide(300, 10), scanned, errRead),
			Entry("a packed part gone after the open", wide(2, 1), reached,
				os.ErrNotExist),
			Entry("a chunked part gone after the open", wide(300, 10), reached,
				os.ErrNotExist),
			Entry("a scan of a part gone after the open", wide(300, 10), scanned,
				os.ErrNotExist),
			Entry("a packed part read canceled", wide(2, 1), reached,
				context.Canceled),
		)
	})

	// A budget under 512 KiB packs no part, so its records have a time index.
	for _, budget := range []struct {
		name string
		size int
	}{{"packed", 0}, {"not packed", 256 << 10}} {
		Describe("Reaching in a part that is "+budget.name, func() {
			BeforeEach(func() { open(budget.size, noFailure) })

			// load returns the Preload that Reaching fills for key 5 in part 1 of head
			// 2, and what Reaching returns.
			load := func(
				first, last telem.TimeStamp,
				kills []state.Kill,
				cachedOnly bool,
			) (p state.Preload, ok bool, err error) {
				mu.Lock()
				ch := &state.Channel{
					Key: 5, Parts: heads[2], Oldest: 1, Newest: 1, Kills: kills,
				}
				mu.Unlock()
				ok, err = c.Cache().Reaching(&p, ch, first, last, cachedOnly)
				return p, ok, err
			}
			// reaching returns the records of load.
			reaching := func(
				first, last telem.TimeStamp,
				kills []state.Kill,
				cachedOnly bool,
			) ([]state.Segment, bool, error) {
				p, ok, err := load(first, last, kills, cachedOnly)
				return p.Segments, ok, err
			}
			It("Should find, in order of identity, each live record whose pointers "+
				"reach a range", func() {
				// Backfills leave stamps out of the order of identity, and segment 2
				// has two pointers far apart.
				stamps := []telem.TimeStamp{50, 10, 90, 30, 70, 20, 60}
				segs := make([]state.Segment, len(stamps))
				for i, stamp := range stamps {
					segs[i] = sealed(uint64(i+1), stamp)
				}
				segs[1].Pointers = state.NewPointers(
					segs[1].Pointers.At(0),
					state.Pointer{
						First: 200, Last: 210, Alignment: telem.NewAlignment(2, 1),
						Offset: 8, Length: 8, Samples: 1,
					},
				)
				segs[1].Length = 16
				switchTo(2, withSealed(segs...))
				all := MustSucceed(read(2, 1, 5))
				for first := telem.TimeStamp(0); first <= 220; first += 5 {
					for _, last := range []telem.TimeStamp{first, first + 15, first + 100} {
						var want []state.Segment
						for _, seg := range all {
							for _, p := range seg.Pointers.All() {
								if p.First <= last && first <= p.Last {
									seg.Part = 1
									want = append(want, seg)
									break
								}
							}
						}
						got, ok := MustSucceed2(reaching(first, last, nil, false))
						Expect(ok).To(BeTrue())
						Expect(got).To(Equal(want), "range %d to %d", first, last)
					}
				}
				killed := []state.Kill{{Key: 5, Segment: 2, Generation: 2}}
				got, _ := MustSucceed2(reaching(0, 220, killed, false))
				Expect(ids(got)).To(Equal([]uint64{1, 3, 4, 5, 6, 7}))
			})

			It("Should find the nearest live pointers across parts outside a gap",
				func() {
					old := []state.Segment{sealed(1, 10), sealed(2, 15)}
					switchTo(2, withSealed(old...))
					old[0].Part, old[1].Part = 1, 1
					switchTo(
						3,
						withSealed(old[0], old[1], sealed(3, 30), sealed(4, 25)),
					)
					mu.Lock()
					ch := &state.Channel{Key: 5, Parts: heads[3], Oldest: 1, Newest: 2}
					mu.Unlock()
					pair := func() []telem.TimeStamp {
						GinkgoHelper()
						p := state.Preload{Neighbors: true}
						Expect(c.Cache().Reaching(&p, ch, 19, 21, false)).To(BeTrue())
						Expect(p.Segments).To(BeEmpty())
						return []telem.TimeStamp{p.Before.Last, p.After.First}
					}
					Expect(pair()).To(Equal([]telem.TimeStamp{15, 25}))
					ch.Kills = []state.Kill{
						{Key: 5, Segment: 2, Generation: 2},
						{Key: 5, Segment: 4, Generation: 3},
					}
					Expect(pair()).To(Equal([]telem.TimeStamp{10, 30}))
					ch.Kills = nil
					ch.Parts = slices.Clone(ch.Parts)
					ch.Parts[0].Dead, ch.Parts[1].Dead = []byte{2}, []byte{2}
					Expect(pair()).To(Equal([]telem.TimeStamp{10, 30}))
				})

			It("Should name the part of each record, which Range does not", func() {
				switchTo(2, withSealed(sealed(1, 10), sealed(2, 20)))
				got, _ := MustSucceed2(reaching(0, 100, nil, false))
				Expect(got).To(HaveLen(2))
				Expect(got).To(HaveEach(HaveField("Part", uint64(1))))
				Expect(MustSucceed(read(2, 1, 5))).
					To(HaveEach(HaveField("Part", uint64(0))))
			})

			It(
				"Should read no part with cachedOnly, and serve the records that a read "+
					"cached once the part is gone",
				func() {
					switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
					got, ok := MustSucceed2(reaching(15, 25, nil, true))
					Expect(ok).To(BeFalse())
					Expect(got).To(BeEmpty())
					Expect(ids(MustSucceed(read(2, 1, 5)))).To(Equal([]uint64{1, 2, 3}))
					Expect(fs.Remove(partFile)).To(Succeed())
					got, ok = MustSucceed2(reaching(15, 25, nil, true))
					Expect(ok).To(BeTrue())
					Expect(ids(got)).To(Equal([]uint64{2}))
				},
			)

			It("Should read no records of a part whose stamps miss the range", func() {
				switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
				Expect(fs.Remove(partFile)).To(Succeed())
				for _, cachedOnly := range []bool{false, true} {
					got, ok := MustSucceed2(reaching(31, 100, nil, cachedOnly))
					Expect(ok).To(BeTrue())
					Expect(got).To(BeEmpty())
				}
				Expect(reaching(30, 100, nil, false)).Error().
					To(MatchError(place.ErrCorrupt))
			})
		})

		Describe("Next in a part that is "+budget.name, func() {
			BeforeEach(func() { open(budget.size, noFailure) })

			// next returns what Next returns for key 5 in the parts of the head of
			// generation from part 1 on.
			next := func(
				generation uint64,
				from telem.TimeStamp,
				kills ...state.Kill,
			) (state.Ref, bool, error) {
				mu.Lock()
				parts := heads[generation]
				mu.Unlock()
				newest := parts[len(parts)-1].ID
				ch := &state.Channel{
					Key: 5, Parts: parts, Oldest: 1, Newest: newest, Kills: kills,
				}
				return c.Cache().Next(ch, from, state.Ref{})
			}
			// span returns seg with one pointer from first to last.
			span := func(seg state.Segment, first, last telem.TimeStamp) state.Segment {
				p := seg.Pointers.At(0)
				p.First, p.Last = first, last
				seg.Pointers = state.NewPointers(p)
				return seg
			}

			It("Should find the first live pointer in time over every part, with its "+
				"record and its part", func() {
				// Backfills leave stamps out of the order of identity and of part, and
				// segment 2 has two pointers far apart.
				two := span(sealed(2, 10), 10, 14)
				two.Pointers = state.NewPointers(two.Pointers.At(0), state.Pointer{
					First: 200, Last: 210, Alignment: telem.NewAlignment(2, 1),
					Offset: 8, Length: 8, Samples: 1,
				})
				two.Length = 16
				old := []state.Segment{span(sealed(1, 50), 50, 58), two, sealed(3, 90)}
				late := []state.Segment{
					span(sealed(4, 30), 30, 34),
					sealed(5, 220),
					sealed(6, 120),
				}
				switchTo(2, withSealed(old...))
				for i := range old {
					old[i].Part = 1
				}
				switchTo(3, withSealed(append(slices.Clone(old), late...)...))
				for i := range late {
					late[i].Part = 2
				}
				all := append(slices.Clone(old), late...)
				kill := state.Kill{Key: 5, Segment: 4, Generation: 3}
				for from := telem.TimeStamp(0); from <= 225; from++ {
					for _, kills := range [][]state.Kill{nil, {kill}} {
						var (
							want  state.Ref
							found bool
						)
						for _, seg := range all {
							if len(kills) > 0 && seg.ID == kill.Segment {
								continue
							}
							for _, ptr := range seg.Pointers.All() {
								if ptr.Last >= from &&
									(!found || ptr.First < want.Pointer.First) {
									want = state.Ref{Segment: seg, Pointer: ptr}
									found = true
								}
							}
						}
						got, ok := MustSucceed2(next(3, from, kills...))
						Expect(ok).To(Equal(found), "from %d", from)
						Expect(got).To(Equal(want), "from %d", from)
					}
				}
			})

			It("Should find with Newest the live pointer that ends last over every "+
				"part, with its record and its part", func() {
				// The later part holds a backfill, so the last stamp is in the earlier
				// part.
				old := []state.Segment{sealed(1, 50), span(sealed(2, 90), 90, 94)}
				switchTo(2, withSealed(old...))
				late := []state.Segment{span(sealed(3, 30), 30, 34)}
				switchTo(3, withSealed(append(slices.Clone(old), late...)...))
				newest := func(kills ...state.Kill) (state.Ref, bool, error) {
					mu.Lock()
					parts := heads[3]
					mu.Unlock()
					return c.Cache().Newest(&state.Channel{
						Key: 5, Parts: parts, Oldest: 1, Newest: 2, Kills: kills,
					})
				}
				got, ok := MustSucceed2(newest())
				Expect(ok).To(BeTrue())
				want := old[1]
				want.Part = 1
				Expect(got).To(Equal(state.Ref{
					Segment: want, Pointer: want.Pointers.At(0),
				}))
				got, ok = MustSucceed2(newest(
					state.Kill{Key: 5, Segment: 2, Generation: 3},
				))
				Expect(ok).To(BeTrue())
				Expect(got.Segment.ID).To(Equal(uint64(1)))
			})

			It("Should return the error of a part that Newest cannot read", func() {
				switchTo(2, withSealed(sealed(1, 10)))
				Expect(fs.Remove(partFile)).To(Succeed())
				mu.Lock()
				parts := heads[2]
				mu.Unlock()
				Expect(c.Cache().Newest(&state.Channel{
					Key: 5, Parts: parts, Oldest: 1, Newest: 1,
				})).Error().To(MatchError(checkpoint.ErrPartReadFailed))
			})

			It("Should leave out a record that a dead mark of the head marks", func() {
				switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
				switchTo(3, withKills(withSealed(sealed(2, 20), sealed(3, 30)), 2, 1))
				got, ok := MustSucceed2(next(2, 5))
				Expect(ok).To(BeTrue())
				Expect(got.Segment.ID).To(Equal(uint64(1)))
				got, ok = MustSucceed2(next(3, 5))
				Expect(ok).To(BeTrue())
				Expect(got.Segment.ID).To(Equal(uint64(2)))
			})

			DescribeTable("Should skip a part when another key ties a retained stamp",
				func(far, tie int) {
					other := sealed(2, telem.TimeStamp(tie))
					other.Clock = 6
					head := withSealed(sealed(1, telem.TimeStamp(far)))
					head.Channels = append(head.Channels, state.NewChannel(6, other))
					switchTo(2, head)
					Expect(fs.Remove(partFile)).To(Succeed())
					left, right := sealed(3, 11), sealed(4, 14)
					ch := state.NewChannel(5, left, right)
					mu.Lock()
					ch.Parts, ch.Oldest, ch.Newest = heads[2], 1, 1
					mu.Unlock()
					next := state.Ref{Segment: right, Pointer: right.Pointers.At(0)}
					got, ok := MustSucceed2(c.Cache().Next(ch, 12, next))
					Expect(ok).To(BeTrue())
					Expect(got).To(Equal(next))
					p := state.Preload{Neighbors: true}
					Expect(c.Cache().Reaching(&p, ch, 12, 12, false)).To(BeTrue())
					Expect(p.Segments).To(BeEmpty())
					empty := &state.Channel{
						Key:    5,
						Oldest: 1,
						Newest: 1,
						Parts:  ch.Parts,
					}
					p = state.Preload{Neighbors: true}
					Expect(c.Cache().Reaching(&p, empty, 12, 12, false)).Error().
						To(MatchError(checkpoint.ErrPartReadFailed))
					Expect(
						c.Cache().Next(ch, telem.TimeStamp(far), state.Ref{}),
					).Error().
						To(MatchError(checkpoint.ErrPartReadFailed))
				},
				Entry("before the request", 3, 11),
				Entry("after the request", 30, 14),
			)

			It("Should read no records of a part whose stamps end before from", func() {
				switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
				Expect(fs.Remove(partFile)).To(Succeed())
				_, ok := MustSucceed2(next(2, 31))
				Expect(ok).To(BeFalse())
				Expect(next(2, 30)).Error().To(SatisfyAll(
					MatchError(checkpoint.ErrPartReadFailed),
					MatchError(place.ErrCorrupt),
				))
			})

			It("Should refuse a part that the cache does not name", func() {
				switchTo(2, withSealed(sealed(1, 10)))
				ch := &state.Channel{
					Key: 5, Parts: []state.Part{{ID: 9}}, Oldest: 9, Newest: 9,
				}
				Expect(c.Cache().Next(ch, 0, state.Ref{})).Error().
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
			})
		})

		Describe("Scan in a part that is "+budget.name, func() {
			BeforeEach(func() { open(budget.size, noFailure) })

			type record struct {
				key uint32
				id  uint64
			}
			// scan returns the records that Scan yields for part 1 of the head of
			// generation, where kills holds the kills of each key that it asks for.
			scan := func(
				generation uint64,
				kills map[uint32][]state.Kill,
			) ([]record, error) {
				mu.Lock()
				hp := heads[generation][0]
				mu.Unlock()
				var out []record
				err := c.Cache().Scan(
					hp,
					func(key uint32) ([]state.Kill, bool) {
						ks, ok := kills[key]
						return ks, ok
					},
					func(key uint32, seg state.Segment) {
						out = append(out, record{key, seg.ID})
					},
				)
				return out, err
			}
			three := map[uint32][]state.Kill{1: nil, 2: nil, 3: nil}

			// everything returns the records that Scan yields of each key for part 1 of
			// head 2, and its error.
			everything := func() (map[uint32][]state.Segment, error) {
				mu.Lock()
				hp := heads[2][0]
				mu.Unlock()
				got := make(map[uint32][]state.Segment)
				err := c.Cache().Scan(
					hp,
					func(uint32) ([]state.Kill, bool) { return nil, true },
					func(key uint32, seg state.Segment) { got[key] = append(got[key], seg) },
				)
				return got, err
			}

			DescribeTable("Should yield each record of a part that",
				func(s *state.Snapshot) {
					switchTo(2, s)
					got := MustSucceed(everything())
					Expect(got).To(HaveLen(len(s.Channels)))
					for _, ch := range s.Channels {
						Expect(got[ch.Key]).To(Equal(records(ch)))
					}
				},
				Entry("fits in a chunk", wide(3, 2)),
				Entry("spans chunks", wide(300, 10)),
				Entry("has more segments than a batch", wide(300, 30)),
				Entry("has one key with more segments than a batch", wide(1, 9_000)),
				Entry("has older segments in a later key", func() *state.Snapshot {
					s := wide(300, 10)
					for i, ch := range s.Channels {
						ch.Key = uint32(len(s.Channels) - i)
					}
					slices.Reverse(s.Channels)
					return s
				}()),
				Entry("has segments with more pointers than a batch",
					long(1, 70_000, 40_000, 30_000, 2)),
			)

			DescribeTable(
				"Should return the error of a chunk after the records of the "+
					"batches before it, when a part has",
				func(s *state.Snapshot, chunk int64) {
					switchTo(2, s)
					flip(fs, partFile, bodyStart+chunk*chunkSize+100)
					got, err := everything()
					Expect(err).To(SatisfyAll(
						MatchError(checkpoint.ErrPartReadFailed),
						MatchError(place.ErrCorrupt),
					))
					want := records(s.Channels[0])
					Expect(got[1]).To(Equal(want[:len(got[1])]))
					Expect(len(got[1])).To(And(
						BeNumerically(">", 0), BeNumerically("<", len(want)),
					))
				},
				// The last chunk of each part also holds the tables.
				Entry(
					"more segments than a batch, in 10 chunks",
					wide(1, 9_000),
					int64(8),
				),
				Entry("more pointers than a batch, in 44 chunks",
					long(40_000, 40_000), int64(42)),
			)

			It(
				"Should leave out a record that a dead mark or a kill ends, and each "+
					"key that the caller leaves out",
				func() {
					s := wide(3, 3)
					switchTo(2, s)
					s.Kills = []state.Kill{{Key: 1, Segment: 2, Generation: 2}}
					switchTo(3, s)
					Expect(scan(3, map[uint32][]state.Kill{
						1: nil,
						3: {{Key: 3, Segment: 7, Generation: 3}},
					})).To(Equal([]record{{1, 1}, {1, 3}, {3, 8}, {3, 9}}))
					Expect(scan(3, map[uint32][]state.Kill{
						2: {{Key: 2, All: true, Generation: 2}},
						// A part does not hold what a kill of a log before it ended.
						3: {{Key: 3, All: true, Generation: 1}},
					})).To(Equal([]record{{3, 7}, {3, 8}, {3, 9}}))
				},
			)

			It(
				"Should leave out a record with a dead mark after the first batch",
				func() {
					s := wide(1, 9_000)
					switchTo(2, s)
					s.Kills = []state.Kill{{Key: 1, Segment: 8_000, Generation: 2}}
					switchTo(3, s)
					got := MustSucceed(scan(3, map[uint32][]state.Kill{1: nil}))
					Expect(got).To(HaveLen(8_999))
					Expect(got).ToNot(ContainElement(record{1, 8_000}))
				},
			)

			It("Should give the records of each key to Range after it", func() {
				s := wide(3, 2)
				switchTo(2, s)
				Expect(scan(2, three)).To(HaveLen(6))
				Expect(read(2, 1, 2)).To(Equal(records(s.Channels[1])))
			})

			DescribeTable(
				"Should name the part that it cannot read",
				func(damage func(), want, not types.GomegaMatcher) {
					switchTo(2, wide(300, 10))
					damage()
					Expect(scan(2, three)).Error().To(SatisfyAll(
						MatchError(checkpoint.ErrPartReadFailed),
						MatchError(ContainSubstring(partFile)),
						want,
						Not(not),
					))
				},
				Entry(
					"one chunk fails its check",
					func() { flip(fs, partFile, bodyStart+2*chunkSize+100) },
					MatchError(place.ErrCorrupt),
					MatchError(errRead),
				),
				Entry(
					"the file is missing",
					func() { Expect(fs.Remove(partFile)).To(Succeed()) },
					SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring("part 1 is missing")),
					),
					MatchError(errRead),
				),
				Entry(
					"the disk fails the read",
					func() { fs.failRead = partFile },
					MatchError(errRead),
					MatchError(place.ErrCorrupt),
				),
			)

			It("Should refuse a part that the cache does not name", func() {
				switchTo(2, wide(3, 2))
				Expect(c.Cache().Scan(state.Part{ID: 9}, nil, nil)).
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
			})
		})

		Describe("Users in a part that is "+budget.name, func() {
			BeforeEach(func() { open(budget.size, noFailure) })

			// data returns a sealed segment at stamp that names clock.
			data := func(id uint64, clock uint32, stamp telem.TimeStamp) state.Segment {
				seg := sealed(id, stamp)
				seg.Clock = clock
				return seg
			}
			// used returns what Users returns for clock in the parts of the head of
			// generation.
			used := func(
				generation uint64,
				clock uint32,
				first, last telem.TimeStamp,
				cachedOnly bool,
			) ([]state.User, bool, error) {
				mu.Lock()
				parts := heads[generation]
				mu.Unlock()
				return c.Cache().Users(clock, parts, first, last, nil, cachedOnly)
			}
			// user returns seg of key as Users returns it from part 1.
			user := func(key uint32, seg state.Segment) state.User {
				seg.Part = 1
				return state.User{Key: key, Segment: seg}
			}
			// stored returns a snapshot of clock 5, with keys 6 and 8 on it and key 7
			// on clock 9. Key 6 holds segs.
			stored := func(segs ...state.Segment) *state.Snapshot {
				s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
				s.Channels = append(
					s.Channels,
					state.NewChannel(6, segs...),
					state.NewChannel(7, data(6, 9, 20)),
					state.NewChannel(8, data(7, 5, 20)),
				)
				return s
			}

			It(
				"Should find each record of another key that names a clock and reaches a "+
					"range",
				func() {
					switchTo(2, stored(data(4, 5, 10), data(5, 5, 20)))
					got, ok := MustSucceed2(used(2, 5, 15, 25, false))
					Expect(ok).To(BeTrue())
					Expect(got).To(HaveExactElements(
						user(6, data(5, 5, 20)), user(8, data(7, 5, 20)),
					))
					got, ok = MustSucceed2(used(2, 9, 0, 100, false))
					Expect(ok).To(BeTrue())
					Expect(got).To(HaveExactElements(user(7, data(6, 9, 20))))
				},
			)

			It("Should leave out a record that a dead mark of the head marks", func() {
				switchTo(2, stored(data(4, 5, 10), data(5, 5, 20)))
				next := stored(data(4, 5, 10))
				next.Kills = []state.Kill{{Key: 6, Segment: 5, Generation: 2}}
				switchTo(3, next)
				got, _ := MustSucceed2(used(3, 5, 15, 25, false))
				Expect(got).To(HaveExactElements(user(8, data(7, 5, 20))))
				got, _ = MustSucceed2(used(2, 5, 15, 25, false))
				Expect(got).To(HaveLen(2))
			})

			It(
				"Should read no records of a part that names no data segment of the clock "+
					"or whose stamps miss the range",
				func() {
					switchTo(2, stored(data(4, 5, 10)))
					MustSucceed2(used(2, 10, 0, 100, false))
					Expect(fs.Remove(partFile)).To(Succeed())
					for _, cachedOnly := range []bool{false, true} {
						got, ok := MustSucceed2(used(2, 10, 0, 100, cachedOnly))
						Expect(ok).To(BeTrue())
						Expect(got).To(BeEmpty())
						got, ok = MustSucceed2(used(2, 5, 31, 100, cachedOnly))
						Expect(ok).To(BeTrue())
						Expect(got).To(BeEmpty())
					}
					if budget.name == "packed" {
						// The first read got the whole part.
						got, _ := MustSucceed2(used(2, 5, 20, 100, false))
						Expect(got).To(HaveExactElements(user(8, data(7, 5, 20))))
						return
					}
					Expect(used(2, 5, 30, 100, false)).Error().
						To(MatchError(place.ErrCorrupt))
				},
			)

			It(
				"Should read no part with cachedOnly, and serve the records that a read "+
					"cached once the part is gone",
				func() {
					switchTo(2, stored(data(4, 5, 10)))
					got, ok := MustSucceed2(used(2, 5, 0, 100, true))
					Expect(ok).To(BeFalse())
					Expect(got).To(BeEmpty())
					want, _ := MustSucceed2(used(2, 5, 0, 100, false))
					Expect(want).To(HaveLen(2))
					Expect(fs.Remove(partFile)).To(Succeed())
					got, ok = MustSucceed2(used(2, 5, 0, 100, true))
					Expect(ok).To(BeTrue())
					Expect(got).To(Equal(want))
				},
			)

			It(
				"Should report whether a live record of another key names a clock",
				func() {
					switchTo(2, stored(data(4, 5, 10)))
					mu.Lock()
					parts := heads[2]
					mu.Unlock()
					var asked []uint32
					kills := map[uint32][]state.Kill{
						6: {{Key: 6, Segment: 4, Generation: 2}},
					}
					uses := func(clock uint32, dropped ...uint32) bool {
						GinkgoHelper()
						asked = nil
						return MustSucceed(c.Cache().Used(
							clock,
							parts,
							func(key uint32) ([]state.Kill, bool) {
								asked = append(asked, key)
								return kills[key], !slices.Contains(dropped, key)
							},
						))
					}
					Expect(uses(5)).To(BeTrue())
					Expect(uses(5, 8)).To(BeFalse())
					Expect(uses(9)).To(BeTrue())
					Expect(uses(10)).To(BeFalse())
					Expect(asked).To(BeEmpty())
					kills = nil
					Expect(uses(5)).To(BeTrue())
					Expect(asked).ToNot(ContainElement(uint32(8)))
				},
			)

			It("Should refuse a part that the cache does not name", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(c.Cache().Users(5, []state.Part{{ID: 9}}, 0, 100, nil, false)).
					Error().
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
			})

			// clocksOf returns what ClocksOf returns for keys in part 1 of the head of
			// generation 2.
			clocksOf := func(
				first, last telem.TimeStamp,
				keys ...uint32,
			) ([]uint32, error) {
				mu.Lock()
				hp := heads[2][0]
				mu.Unlock()
				return c.Cache().ClocksOf(hp, keys, first, last)
			}

			DescribeTable("Should give each clock that the records of keys name",
				func(want []uint32, keys ...uint32) {
					switchTo(2, stored(data(4, 5, 10), data(5, 9, 20)))
					Expect(clocksOf(20, 100, keys...)).To(ConsistOf(want))
				},
				Entry("of one key", []uint32{5}, uint32(8)),
				Entry("of a key with several, also one outside the range",
					[]uint32{5, 9}, uint32(6)),
				Entry("of several keys, in any order",
					[]uint32{5, 9}, uint32(8), uint32(7)),
				Entry("of a key that is only its own clock", nil, uint32(5)),
				Entry("of a key that the part does not hold", nil, uint32(11)),
				Entry("of no key", nil),
			)

			It("Should give no clocks of a part whose stamps miss the range, with no "+
				"read of it", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(fs.Remove(partFile)).To(Succeed())
				Expect(clocksOf(31, 100, 6)).To(BeEmpty())
				Expect(clocksOf(30, 100, 6)).Error().To(SatisfyAll(
					MatchError(checkpoint.ErrPartReadFailed),
					MatchError(place.ErrCorrupt),
				))
			})

			It("Should refuse a part that the cache does not name", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(c.Cache().ClocksOf(state.Part{ID: 9}, []uint32{6}, 0, 100)).
					Error().
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
			})

			// clocks returns what Clocks returns for key in the parts of the head of
			// generation 2.
			clocks := func(key uint32) ([]uint32, error) {
				mu.Lock()
				parts := heads[2]
				mu.Unlock()
				return c.Cache().Clocks(
					&state.Channel{Key: key, Parts: parts, Oldest: 1, Newest: 1},
				)
			}

			It("Should give each clock that the records of a key in parts can name",
				func() {
					switchTo(2, stored(data(4, 5, 10), data(5, 5, 20)))
					if budget.name == "packed" {
						Expect(clocks(6)).To(Equal([]uint32{5}))
						Expect(clocks(7)).To(Equal([]uint32{9}))
						return
					}
					// A part that is not packed names its clocks for all its keys.
					Expect(clocks(6)).To(Equal([]uint32{5, 9}))
					Expect(clocks(7)).To(Equal([]uint32{5, 9}))
				})

			It("Should give no clocks of a key that no record of the parts holds",
				func() {
					switchTo(2, stored(data(4, 5, 10)))
					Expect(clocks(11)).To(BeEmpty())
				})

			It("Should fail on a part that is missing", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(fs.Remove(partFile)).To(Succeed())
				Expect(clocks(6)).Error().To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("part 1 is missing")),
				))
			})

			It("Should refuse parts that the head does not name", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(c.Cache().Clocks(&state.Channel{
					Key: 6, Parts: []state.Part{{ID: 9}}, Oldest: 9, Newest: 9,
				})).Error().
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
				Expect(c.Cache().Clocks(&state.Channel{Key: 6, Oldest: 1, Newest: 1})).
					Error().
					To(MatchError(ContainSubstring("which its head does not name")))
			})

			// before returns what Before returns for key 6 and end in the parts of the
			// head of generation 2, whose one part starts at stamp 10.
			before := func(end telem.TimeStamp) (bool, error) {
				mu.Lock()
				parts := heads[2]
				mu.Unlock()
				return c.Cache().Before(
					&state.Channel{Key: 6, Parts: parts, Oldest: 1, Newest: 1},
					end,
				)
			}

			DescribeTable(
				"Should report whether a range ends before every part of a key",
				func(end telem.TimeStamp, want bool) {
					switchTo(2, stored(data(4, 5, 10)))
					Expect(before(end)).To(Equal(want))
				},
				Entry(
					"an end before the first stamp of the part",
					telem.TimeStamp(9),
					true,
				),
				Entry(
					"an end at the first stamp of the part",
					telem.TimeStamp(10),
					true,
				),
				Entry(
					"an end after the first stamp of the part",
					telem.TimeStamp(11),
					false,
				),
			)

			It("Should read only the bounds that the head names, with no part file",
				func() {
					switchTo(2, stored(data(4, 5, 10)))
					Expect(fs.Remove(partFile)).To(Succeed())
					Expect(before(10)).To(BeTrue())
					Expect(before(11)).To(BeFalse())
				})

			It("Should refuse a part that the cache does not name", func() {
				switchTo(2, stored(data(4, 5, 10)))
				Expect(c.Cache().Before(&state.Channel{
					Key: 6, Parts: []state.Part{{ID: 9}}, Oldest: 9, Newest: 9,
				}, 10)).Error().
					To(MatchError(ContainSubstring("part 9 is not one that the cache names")))
			})
		})
	}

	Describe("Clocks and users in a part of the default size", func() {
		const rare, common, others = 5_000, 5_001, 5_002
		var (
			reads int
			keys  []uint32
			parts []state.Part
			// users holds the keys with a record on rare and on common. The second
			// half of the records of a key on common is on others.
			users = map[uint32][]uint32{
				rare:   {700},
				common: {3, 400, 800, 1_200, 1_600, 2_499},
			}
		)
		BeforeEach(func() {
			open(0, noFailure)
			s := wide(2_500, 50)
			keys = make([]uint32, 0, len(s.Channels))
			for i, ch := range s.Channels {
				keys = append(keys, ch.Key)
				segs := records(ch)
				for j := range segs {
					switch {
					case slices.Contains(users[rare], ch.Key):
						segs[j].Clock = rare
					case j < 25 && slices.Contains(users[common], ch.Key):
						segs[j].Clock = common
					default:
						segs[j].Clock = others
					}
				}
				s.Channels[i] = state.NewChannel(ch.Key, segs...)
			}
			switchTo(2, s)
			Expect(len(fileBytes(fs, partFile))).To(BeNumerically(">", 8<<20))
			mu.Lock()
			parts = heads[2]
			mu.Unlock()
			fs.mu.Lock()
			reads = 0
			fs.onRead = func(name string, _ int64, _ int, err error) error {
				if name == partFile {
					reads++
				}
				return err
			}
			fs.mu.Unlock()
		})

		It("Should read the records of the users of a clock, and of no other key",
			func() {
				read := func(clock uint32) ([]state.User, bool, error) {
					return c.Cache().Users(
						clock, parts, telem.TimeStampMin, telem.TimeStampMax, nil, false,
					)
				}
				used := func(clock uint32) (of []uint32, count int) {
					GinkgoHelper()
					got, _ := MustSucceed2(read(clock))
					for _, u := range got {
						Expect(u.Segment.Clock).To(Equal(clock))
						of = append(of, u.Key)
					}
					return slices.Compact(of), len(got)
				}
				of, count := used(rare)
				Expect(of).To(Equal(users[rare]))
				Expect(count).To(Equal(50))
				// The first question also reads the segment records once.
				Expect(reads).To(BeNumerically("<", 100))
				reads = 0
				of, count = used(common)
				Expect(of).To(Equal(users[common]))
				Expect(count).To(Equal(25 * len(of)))
				Expect(reads).To(BeNumerically("<=", 4*len(of)))
			})

		It("Should read the segment records once for the clocks of any keys", func() {
			clocksOf := func(keys ...uint32) ([]uint32, error) {
				return c.Cache().ClocksOf(
					parts[0], keys, telem.TimeStampMin, telem.TimeStampMax,
				)
			}
			Expect(clocksOf(keys...)).To(Equal([]uint32{rare, common, others}))
			Expect(reads).To(BeNumerically("<", 100))
			reads = 0
			Expect(clocksOf(users[common]...)).To(Equal([]uint32{common, others}))
			Expect(clocksOf(1, 2)).To(Equal([]uint32{others}))
			Expect(reads).To(BeZero())
		})
	})

	Context("With a clean that fails", func() {
		var failed chan uint64
		BeforeEach(func() {
			failed = make(chan uint64, 1)
			open(0, func(generation uint64, _ error) { failed <- generation })
		})

		It("Should keep the parts of every older head until a later clean removes the "+
			"heads", func() {
			for g := uint64(2); g <= 5; g++ {
				Expect(log.Prepare(fs, g, logSize)).To(Succeed())
			}
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
			switchTo(3, withKills(withSealed(sealed(1, 10)), 2, 2, 3))
			// A failed read of head 3 stops the clean before it removes head 2.
			fs.mu.Lock()
			fs.failRead = checkpoint.Name(3)
			fs.mu.Unlock()
			switchTo(4, withSealed(sealed(1, 10)))
			Eventually(failed).Should(Receive(Equal(uint64(4))))
			Expect(fs.Exists(checkpoint.Name(2))).To(BeTrue())
			Expect(droppedBy(4)).To(BeEmpty())
			fs.mu.Lock()
			fs.failRead = ""
			fs.mu.Unlock()
			switchTo(5, withSealed(sealed(1, 10)))
			Expect(fs.Exists(checkpoint.Name(2))).To(BeFalse())
			Expect(droppedBy(5)).To(Equal([]uint64{1}))
		})
	})

	DescribeTable("Should keep records of two parts that share a slot until forgotten",
		func(first, second, want uint64) {
			open(512<<10, noFailure)
			switchTo(2, wide(1, 1))
			s := wide(1, 2)
			s.Limits.Parts = 9
			switchTo(3, s)
			check := func(part, id uint64) {
				GinkgoHelper()
				segs := MustSucceed(read(3, part, 1))
				Expect(segs).To(HaveLen(1))
				Expect(segs[0].ID).To(Equal(id))
			}
			check(1, 1)
			check(9, 2)
			Expect(fs.Remove(partFile)).To(Succeed())
			Expect(fs.Remove(checkpoint.PartName(9))).To(Succeed())
			check(1, 1)
			check(9, 2)
			c.Cache().Forget(first)
			Expect(read(3, first, 1)).Error().To(
				MatchError(ContainSubstring("not one that the cache names")),
			)
			check(second, want)
		},
		Entry("older part first", uint64(1), uint64(9), uint64(2)),
		Entry("newer part first", uint64(9), uint64(1), uint64(1)),
	)

	It("Should clear the slot of a part that the cache evicts", func() {
		open(512<<10, noFailure)
		for i := 1; i <= 6; i++ {
			switchTo(uint64(i+1), wide(1, 600*i))
			Expect(read(uint64(i+1), uint64(i), 1)).To(HaveLen(600))
		}
		Expect(fs.Remove(partFile)).To(Succeed())
		Expect(read(2, 1, 1)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("part 1 is missing")),
		))
	})

	It("Should read a key larger than a shard without retaining it", func() {
		open(1<<20, noFailure)
		s := wide(1, 4500)
		switchTo(2, s)
		Expect(read(2, 1, 1)).To(Equal(records(s.Channels[0])))
		Expect(fs.Remove(partFile)).To(Succeed())
		Expect(read(2, 1, 1)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("part 1 is missing")),
		))
	})

	Context("With a small budget", func() {
		BeforeEach(func() { open(1, noFailure) })

		It("Should drop the least recently used records past its budget", func() {
			switchTo(2, wide(3, 2))
			MustSucceed(read(2, 1, 1))
			MustSucceed(read(2, 1, 2))
			Expect(fs.Remove(partFile)).To(Succeed())
			Expect(read(2, 1, 1)).Error().To(MatchError(place.ErrCorrupt))
		})

		It("Should serve concurrent readers while it drops entries", func() {
			s := wide(50, 4)
			switchTo(2, s)
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					defer GinkgoRecover()
					for range 20 {
						for _, ch := range s.Channels {
							Expect(read(2, 1, ch.Key)).To(Equal(records(ch)))
						}
					}
				})
			}
			wg.Wait()
		})
	})
})
