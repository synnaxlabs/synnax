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
	"context"
	"math/rand/v2"
	"os"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// partProbe counts the opens, the closes, and the damaged reads of each part file, and
// flips a byte of the first chunk in each read of the part damaged. While once is true,
// only the first such read is damaged.
type partProbe struct {
	mu struct {
		sync.Mutex
		damaged       string
		once          bool
		opens, closes map[string]int
		hits          int
	}
}

func newPartProbe() *partProbe {
	p := &partProbe{}
	p.mu.opens, p.mu.closes = map[string]int{}, map[string]int{}
	return p
}

// damage makes each later read of part name fail its check, or none when name is "".
func (p *partProbe) damage(name string, once bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mu.damaged, p.mu.once, p.mu.hits = name, once, 0
}

func (p *partProbe) hits() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mu.hits
}

func (p *partProbe) opens(name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mu.opens[name]
}

// held returns the number of part files that are open.
func (p *partProbe) held() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for name, opens := range p.mu.opens {
		n += opens - p.mu.closes[name]
	}
	return n
}

type partProbeFS struct {
	fs.FS
	probe *partProbe
}

func (f *partProbeFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || flag != os.O_RDONLY || !strings.HasSuffix(name, ".part") {
		return file, err
	}
	f.probe.mu.Lock()
	defer f.probe.mu.Unlock()
	f.probe.mu.opens[name]++
	return &partProbeFile{File: file, name: name, probe: f.probe}, nil
}

// Sub keeps the probe on the directory that Cesium opens, which is the root of f.
func (f *partProbeFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &partProbeFS{FS: sub, probe: f.probe}, nil
}

type partProbeFile struct {
	fs.File
	name  string
	probe *partProbe
}

func (f *partProbeFile) ReadAt(b []byte, off int64) (int, error) {
	// The first chunk of a part starts after the header sector.
	const at = 4096 + 10
	n, err := f.File.ReadAt(b, off)
	f.probe.mu.Lock()
	defer f.probe.mu.Unlock()
	if f.probe.mu.damaged == f.name && off <= at && at < off+int64(n) &&
		(!f.probe.mu.once || f.probe.mu.hits == 0) {
		b[at-off] ^= 0xFF
		f.probe.mu.hits++
	}
	return n, err
}

func (f *partProbeFile) Close() error {
	f.probe.mu.Lock()
	f.probe.mu.closes[f.name]++
	f.probe.mu.Unlock()
	return f.File.Close()
}

var _ = Describe("Check: the physical reads of a damaged part", func() {
	const (
		damagedSlot = 2
		slots       = 6
	)
	var (
		db    *partedDB
		probe *partProbe
		want  []cesium.Frame
		other cesium.Frame
		tr    = slot(damagedSlot).Range(slot(damagedSlot + 1))
	)
	// Each slot of data1 goes to its own part, and so does the one range of data2,
	// which has its own clock and the time of the damaged slot.
	BeforeEach(func(ctx SpecContext) {
		db, probe = openPartedDB(ctx, true), newPartProbe()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: clock2, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data1, Index: clock1, DataType: telem.Int64T},
			cesium.Channel{Key: data2, Index: clock2, DataType: telem.Int64T},
		)).To(Succeed())
		r := rand.New(rand.NewPCG(5, 6570))
		want = nil
		for i := range slots {
			fr := slotFrame(r, i, 20, clock1, data1)
			Expect(write(ctx, db.DB, slot(i), fr)).To(Succeed())
			want = append(want, fr)
			db.switchHead()
		}
		other = slotFrame(r, damagedSlot, 20, clock2, data2)
		Expect(write(ctx, db.DB, slot(damagedSlot), other)).To(Succeed())
		db.switchHead()
		db.switchHead()
		db.fs = &partProbeFS{FS: db.fs, probe: probe}
		db.reopen(ctx)
		Expect(db.parts()).To(HaveLen(slots + 1))
	})

	open := func(keys ...cesium.ChannelKey) *cesium.Iterator {
		GinkgoHelper()
		return MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels: keys, Timed: keys, Bounds: tr,
		}))
	}
	expectFrame := func(iter *cesium.Iterator, fr cesium.Frame) {
		GinkgoHelper()
		for _, key := range fr.KeysSlice() {
			Expect(iter.Value().Get(key).Series).To(HaveLen(1))
			Expect(iter.Value().Get(key).Series[0].Data).
				To(Equal(fr.Get(key).Series[0].Data))
		}
	}
	expectCorrupt := func(err error) {
		GinkgoHelper()
		Expect(err).To(MatchError(place.ErrCorrupt))
		Expect(MustBeOk(errors.AsType[cesium.ChannelError](err)).Key).To(Equal(data1))
	}
	seekFirst := func(ctx context.Context, iter *cesium.Iterator) bool {
		return iter.SeekFirst(ctx)
	}
	seekLast := func(ctx context.Context, iter *cesium.Iterator) bool {
		return iter.SeekLast(ctx)
	}
	boundsThenSeek := func(ctx context.Context, iter *cesium.Iterator) bool {
		iter.SetBounds(tr)
		return iter.SeekFirst(ctx)
	}

	DescribeTable("Should keep the error with no new read until a new seek, then read "+
		"the part again",
		func(
			ctx SpecContext,
			seek func(context.Context, *cesium.Iterator) bool,
		) {
			part := db.parts()[damagedSlot]
			probe.damage(part, false)
			iter := open(data1)
			Expect(seek(ctx, iter)).To(BeFalse())
			expectCorrupt(iter.Error())
			Expect(probe.hits()).To(BeNumerically(">=", 2))
			first := probe.opens(part)
			step := func() {
				GinkgoHelper()
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Value().Count()).To(BeZero())
				Expect(iter.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Value().Count()).To(BeZero())
				expectCorrupt(iter.Error())
			}
			step()
			probe.damage("", false)
			step()
			Expect(probe.opens(part)).To(Equal(first))

			probe.damage(part, false)
			Expect(seek(ctx, iter)).To(BeFalse())
			expectCorrupt(iter.Error())
			Expect(probe.hits()).To(BeNumerically(">=", 2))
			Expect(probe.opens(part)).To(BeNumerically(">", first))

			probe.damage("", false)
			Expect(seek(ctx, iter)).To(BeTrue())
			Expect(iter.Error()).To(Succeed())
			if iter.Next(ctx, cesium.AutoSpan) || iter.Prev(ctx, cesium.AutoSpan) {
				expectFrame(iter, want[damagedSlot])
			} else {
				Fail("the repaired part gives no range")
			}
			Expect(iter.Close()).To(Succeed())
			Expect(probe.held()).To(BeZero())
		},
		Entry("with a seek to the first range", seekFirst),
		Entry("with a seek to the last range", seekLast),
		Entry("with new bounds and a seek", boundsThenSeek),
	)

	It("Should report the damage at Close when the part is good again but no seek came",
		func(ctx SpecContext) {
			probe.damage(db.parts()[damagedSlot], false)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1}, Bounds: tr,
			}))
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			probe.damage("", false)
			expectCorrupt(iter.Close())
			Expect(probe.held()).To(BeZero())
			fr := MustSucceed(db.Read(ctx, tr, clock1, data1))
			for _, key := range []cesium.ChannelKey{clock1, data1} {
				Expect(fr.Get(key).Series).To(HaveLen(1))
				Expect(fr.Get(key).Series[0].Data).
					To(Equal(want[damagedSlot].Get(key).Series[0].Data))
			}
		})

	It("Should serve the read when only the first of the two reads of a chunk is bad",
		func(ctx SpecContext) {
			probe.damage(db.parts()[damagedSlot], true)
			iter := open(data1)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(probe.hits()).To(Equal(1))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Error()).To(Succeed())
			expectFrame(iter, want[damagedSlot])
		})

	It("Should serve a key that no damaged part holds beside the failed key", func(
		ctx SpecContext,
	) {
		probe.damage(db.parts()[damagedSlot], false)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1, data2},
			Timed:    []cesium.ChannelKey{data1, data2},
			Bounds:   tr,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		expectCorrupt(iter.Error())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(data1).Series).To(BeEmpty())
		expectFrame(iter, other)
		expectCorrupt(iter.Close())
		Expect(probe.held()).To(BeZero())
	})

	It("Should give the whole slot or an error for damage in any one part", func(
		ctx SpecContext,
	) {
		for i, part := range db.parts() {
			By("damage in part " + part)
			db.reopen(ctx)
			probe.damage(part, false)
			fr, err := db.Read(ctx, tr, clock1, data1)
			if err != nil {
				Expect(err).To(MatchError(place.ErrCorrupt))
				Expect(fr.Count()).To(BeZero())
				Expect(probe.hits()).To(BeNumerically(">=", 2))
				// D-892 lets a read need the nearest live record on each side.
				Expect(i).To(BeNumerically("~", damagedSlot, 1))
			} else {
				Expect(i).ToNot(Equal(damagedSlot))
				for _, key := range []cesium.ChannelKey{clock1, data1} {
					Expect(fr.Get(key).Series).To(HaveLen(1))
					Expect(fr.Get(key).Series[0].Data).
						To(Equal(want[damagedSlot].Get(key).Series[0].Data))
				}
			}
			Expect(probe.held()).To(BeZero())
			probe.damage("", false)
		}
	})
})

var _ = Describe("Check: a missing part that two frozen keys need", func() {
	DescribeTable(
		"Should fail each key that needs the part and no other, and give the "+
			"old samples after a retry",
		func(ctx SpecContext, shared, reversed, timed bool) {
			db := openPartedDB(ctx, true)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data1, Index: clock1, DataType: telem.Int64T},
				cesium.Channel{Key: data2, Index: clock1, DataType: telem.Int64T},
			)).To(Succeed())
			var (
				old     = telem.NewSeriesSecondsTSV(1, 2, 5)
				current = telem.NewSeriesSecondsTSV(1, 4, 5)
				values1 = telem.NewSeriesV[int64](10, 20, 30)
				values2 = telem.NewSeriesV[int64](40, 50, 60)
				all     = []cesium.ChannelKey{clock1, data1, data2}
			)
			Expect(write(ctx, db.DB, slot(0), telem.MultiFrame(
				all, []telem.Series{old, values1, values2},
			))).To(Succeed())
			db.switchHead()
			r := rand.New(rand.NewPCG(7, 6570))
			var frames []cesium.Frame
			for i := 1; i < 6; i++ {
				fr := slotFrame(r, i, 20, clock1, data1, data2)
				Expect(write(ctx, db.DB, slot(i), fr)).To(Succeed())
				frames = append(frames, fr)
				db.switchHead()
			}
			// The last part holds data1 alone, or both data keys.
			last := slotFrame(r, 6, 20, clock1, data1, data2)
			Expect(write(ctx, db.DB, slot(6), telem.UnaryFrame(
				clock1, last.Get(clock1).Series[0],
			))).To(Succeed())
			db.switchHead()
			tailFrame := telem.UnaryFrame(data1, last.Get(data1).Series[0])
			if shared {
				tailFrame = tailFrame.Append(data2, last.Get(data2).Series[0])
			}
			Expect(write(ctx, db.DB, slot(6), tailFrame)).To(Succeed())
			db.switchHead()
			db.switchHead()
			db.reopen(ctx)
			parts := db.parts()
			Expect(parts).To(HaveLen(8))

			bounds := func(i int) telem.TimeRange { return slot(i).Range(slot(i + 1)) }
			cfg := cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1, data2}, Bounds: bounds(0),
			}
			if reversed {
				cfg.Channels = []cesium.ChannelKey{data2, data1}
			}
			if timed {
				cfg.Timed = cfg.Channels
			}
			iter := MustOpen(db.OpenIterator(cfg))
			expect := func(tr telem.TimeRange, key cesium.ChannelKey, s telem.Series) {
				GinkgoHelper()
				iter.SetBounds(tr)
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Error()).To(Succeed())
				Expect(iter.Value().Get(key).Series).To(HaveLen(1))
				Expect(iter.Value().Get(key).Series[0].Data).To(Equal(s.Data))
			}
			expect(bounds(0), data1, values1)

			deleteKeys(db.DB, data1)
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{clock1, data2}, bounds(0),
			)).To(Succeed())
			Expect(write(ctx, db.DB, slot(0), telem.UnaryFrame(clock1, current))).
				To(Succeed())

			part := parts[len(parts)-1]
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			iter.SetBounds(bounds(1))
			for range 2 {
				Expect(iter.SeekFirst(ctx)).To(Equal(!shared))
				Expect(iter.Error()).To(MatchError(os.ErrNotExist))
				failed := data1
				if shared {
					failed = cfg.Channels[0]
				}
				Expect(MustBeOk(errors.AsType[cesium.ChannelError](iter.Error())).Key).
					To(Equal(failed))
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(Equal(!shared))
				Expect(iter.Value().Get(data1).Series).To(BeEmpty())
				if shared {
					Expect(iter.Value().Count()).To(BeZero())
				} else {
					Expect(iter.Value().Get(data2).Series).To(HaveLen(1))
					Expect(iter.Value().Get(data2).Series[0].Data).
						To(Equal(frames[0].Get(data2).Series[0].Data))
				}
			}
			Expect(db.fs.Rename("held", part)).To(Succeed())
			Expect(iter.Error()).To(MatchError(os.ErrNotExist))

			for _, key := range cfg.Channels {
				expect(bounds(1), key, frames[0].Get(key).Series[0])
				expect(bounds(4), key, frames[3].Get(key).Series[0])
			}
			expect(bounds(0), data1, values1)
			expect(bounds(0), data2, values2)
			if timed {
				Expect(iter.Value().Get(clock1).Series).To(HaveLen(1))
				Expect(iter.Value().Get(clock1).Series[0].Data).To(Equal(old.Data))
			}
			middle := func(s telem.TimeStamp) telem.TimeRange { return s.Range(s + 1) }
			expect(middle(2*telem.SecondTS), data1, telem.NewSeriesV[int64](20))
			expect(middle(2*telem.SecondTS), data2, telem.NewSeriesV[int64](50))
			iter.SetBounds(middle(4 * telem.SecondTS))
			Expect(iter.SeekFirst(ctx) && iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Value().Count()).To(BeZero())
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())

			fresh := MustSucceed(db.Read(ctx, bounds(0), clock1, data2))
			Expect(fresh.Get(clock1).Series).To(HaveLen(1))
			Expect(fresh.Get(clock1).Series[0].Data).To(Equal(current.Data))
			Expect(fresh.Get(data2).Series).To(BeEmpty())
		},
		Entry("a part of one key", false, false, false),
		Entry("a part of one key, timed", false, false, true),
		Entry("a part of one key, the other key first", false, true, true),
		Entry("a part of both keys", true, false, false),
		Entry("a part of both keys, timed", true, false, true),
		Entry("a part of both keys, the other key first", true, true, true),
	)
})
