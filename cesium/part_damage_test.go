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
	"path"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Clock parts", func() {
	It("Should reject a missing second part before starting a chunk",
		func(ctx SpecContext) {
			mem := xfs.NewMem()
			clock := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			db := mustOpenParted(ctx, mem, clock)
			awaitSwitchArmed(clock)
			chs := withIndex(1, 2, telem.Int64T)
			switchTo := func(head string) {
				GinkgoHelper()
				clock.Advance(25 * time.Hour)
				Eventually(
					func() (bool, error) { return mem.Exists(head) },
				).Should(BeTrue())
			}
			heads := []string{"0000000000000002.head", "0000000000000003.head"}
			for n, head := range heads {
				first := int64(4*n + 1)
				stamps := telem.NewSeriesSecondsTSV(
					telem.TimeStamp(first), telem.TimeStamp(first+1),
					telem.TimeStamp(first+2), telem.TimeStamp(first+3),
				)
				data := telem.NewSeriesV(first, first+1, first+2, first+3)
				Expect(
					write(
						ctx,
						db,
						telem.TimeStamp(first)*telem.SecondTS,
						telem.MultiFrame(
							[]cesium.ChannelKey{1, 2}, []telem.Series{stamps, data},
						),
						chs...,
					),
				).To(Succeed())
				switchTo(head)
			}
			switchTo("0000000000000004.head")
			const part = "0000000000000002.part"
			Expect(mem.Rename(part, "held")).To(Succeed())
			Eventually(func() error {
				_, err := db.Read(ctx, (8 * telem.SecondTS).SpanRange(telem.Second), 1)
				return err
			}).Should(MatchError(place.ErrCorrupt))
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{2},
				AutoChunkSize: 2,
			}))
			DeferCleanup(iter.Close)
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(iter.Valid()).To(BeFalse())
			Expect(mem.Rename("held", part)).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(
				iter.Value().Get(2).Series,
			).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
			Expect(iter.Error()).To(Succeed())
		})
})

var _ = Describe("Part reopen", func() {
	It("Should call the clear handler at the first head that commits after an open "+
		"whose head names a part, and not at the open", func(ctx SpecContext) {
		mem := xfs.NewMem()
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		watch, taken := watchHeads()
		cleared := make(chan error, 10)
		open := func() (*cesium.DB, func()) {
			GinkgoHelper()
			db := openParted(ctx, mem, clock,
				watch,
				cesium.WithClearHandler(func(marker error) { cleared <- marker }),
			)
			return db, StartRun(db.Run)
		}
		db, stop := open()
		chs := []testutil.Channel{{Key: 1, IsIndex: true, DataType: telem.TimestampT}}
		Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeries([]telem.TimeStamp{telem.SecondTS}),
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
		Expect(mem.Exists("0000000000000001.part")).To(BeTrue())
		Eventually(cleared).Should(Receive(beMarked(cesium.ErrCheckpointFailed)))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(cleared).ToNot(Receive())
		db, stop = open()
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
		Expect(cleared).ToNot(Receive())
		Expect(write(ctx, db, 2*telem.SecondTS, telem.UnaryFrame(
			cesium.ChannelKey(1),
			telem.NewSeries([]telem.TimeStamp{2 * telem.SecondTS}),
		), chs...)).To(Succeed())
		Eventually(func() chan error {
			clock.Advance(25 * time.Hour)
			return cleared
		}).Should(Receive(beMarked(cesium.ErrCheckpointFailed)))
	})
})

var _ = Describe("Clock discovery after a failed part read", func() {
	DescribeTable("Should read the old clock at the call after a failed part read",
		func(ctx SpecContext, cut, retry bool) {
			db := openPartedDB(ctx, true)
			r := rand.New(rand.NewPCG(3, 7724))
			writeSlot := func(i int, clock cesium.ChannelKey) cesium.Frame {
				GinkgoHelper()
				fr := slotFrame(r, i, 20, clock, data1)
				Expect(write(ctx, db.DB, slot(i), fr, slotChannels(clock, data1)...)).
					To(Succeed())
				db.switchHead()
				return fr
			}
			old := writeSlot(0, clock2)
			writeSlot(1, clock2)
			db.reopen(ctx)
			for i := 2; i < 6; i++ {
				writeSlot(i, clock1)
			}
			db.reopen(ctx)
			other := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{clock1},
				Bounds:   slot(3).Range(slot(4)),
			}))
			Expect(other.SeekFirst(ctx)).To(BeTrue())
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Timed:    []cesium.ChannelKey{data1},
				Bounds:   slot(0).Range(slot(1)),
			}))
			part := db.parts()[0]
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(db.fs.Rename("held", part)).To(Succeed())
			remove := func(clock cesium.ChannelKey, i int) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{clock, data1},
					nil,
					slot(i).Range(slot(i+1)),
				)).To(Succeed())
			}
			remove(clock1, 3)
			if cut {
				remove(clock2, 1)
			}
			Expect(db.fs.Rename(part, "held")).To(Succeed())
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(db.fs.Rename("held", part)).To(Succeed())
			if !retry {
				Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
			} else {
				iter.SetBounds(slot(0).Range(slot(1)))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Error()).To(Succeed())
				for _, key := range []cesium.ChannelKey{clock2, data1} {
					Expect(iter.Value().Get(key).Series).To(HaveLen(1))
					Expect(iter.Value().Get(key).Series[0].Data).
						To(Equal(old.Get(key).Series[0].Data))
				}
				Expect(iter.Close()).To(Succeed())
			}
			// The idle read holds nothing, so its next call reads the state after the
			// delete of its bounds.
			Expect(other.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(other.Error()).To(Succeed())
			Expect(other.Close()).To(Succeed())
		},
		Entry("when the old clock still has every stamp", false, true),
		Entry("when the old clock lost stamps", true, true),
		Entry("when the reader closes before a retry", false, false),
	)
})

var _ = Describe("Two windows on the same clock", func() {
	DescribeTable("Should skip only the data key with the failed window",
		func(ctx SpecContext, keys []cesium.ChannelKey) {
			db := openPartedDB(ctx, true)
			chs := slotChannels(clock1, data1, data2)
			r := rand.New(rand.NewPCG(3, 7724))
			first := slotFrame(r, 0, 20, clock1, data1)
			Expect(write(ctx, db.DB, slot(0), first, chs...)).To(Succeed())
			db.switchHead()
			second := telem.UnaryFrame(data2, first.Get(data1).Series[0])
			Expect(write(ctx, db.DB, slot(0), second, chs...)).To(Succeed())
			db.switchHead()
			db.switchHead()
			db.reopen(ctx)
			parts := db.parts()
			Expect(parts).To(HaveLen(2))
			Expect(db.fs.Rename(parts[1], "held")).To(Succeed())
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: keys,
				Timed:    []cesium.ChannelKey{data1},
				Bounds:   slot(0).Range(slot(1)),
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(MustBeOK(errors.AsType[cesium.ChannelError](iter.Error())).Key).
				To(Equal(data2))
			Expect(db.fs.Rename("held", parts[1])).To(Succeed())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data2).Series).To(BeEmpty())
			for _, key := range []cesium.ChannelKey{clock1, data1} {
				Expect(iter.Value().Get(key).Series).To(HaveLen(1))
				Expect(iter.Value().Get(key).Series[0].Data).
					To(Equal(first.Get(key).Series[0].Data))
			}
			Expect(iter.Error()).To(MatchError(place.ErrCorrupt))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data2).Series).To(HaveLen(1))
			Expect(iter.Value().Get(data2).Series[0].Data).
				To(Equal(first.Get(data1).Series[0].Data))
			Expect(iter.Close()).To(Succeed())
		},
		Entry("failed key first", []cesium.ChannelKey{data2, data1}),
		Entry("failed key last", []cesium.ChannelKey{data1, data2}),
	)
})

var _ = Describe("Unread parts", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })
	// readError matches the error of a read of part 1.
	readError := func(cause types.GomegaMatcher) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrPartReadFailed),
			MatchError(ContainSubstring(partFile)),
			cause,
		)
	}
	// lost matches the cause of an error for a part whose bytes are gone.
	lost := func(message string) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring(message)),
		)
	}
	// take removes the file of the part, and returns its bytes.
	take := func() []byte {
		GinkgoHelper()
		f := MustSucceed(r.Open(partFile, os.O_RDONLY))
		b := make([]byte, MustSucceed(f.Stat()).Size())
		MustSucceed(f.ReadAt(b, 0))
		Expect(f.Close()).To(Succeed())
		Expect(r.Remove(partFile)).To(Succeed())
		return b
	}
	put := func(b []byte) {
		GinkgoHelper()
		f := MustSucceed(r.Open(partFile, os.O_CREATE|os.O_RDWR))
		if len(b) > 0 {
			MustSucceed(f.WriteAt(b, 0))
		}
		Expect(f.Close()).To(Succeed())
	}
	// Each entry damages the part, and returns a function that heals it.
	entries := []TableEntry{
		Entry("the disk fails each read of it, which is no corruption", func() func() {
			r.fail(".part")
			return func() { r.fail("") }
		}, SatisfyAll(
			MatchError(errPartRead),
			Not(MatchError(place.ErrCorrupt)),
		)),
		Entry("its file is missing", func() func() {
			b := take()
			return func() { put(b) }
		}, lost("is missing")),
		Entry("its file is empty", func() func() {
			b := take()
			put(nil)
			return func() { put(b) }
		}, lost("file of 0 bytes has no header sector")),
		Entry("its file holds only zeros", func() func() {
			b := take()
			put(make([]byte, len(b)))
			return func() { put(b) }
		}, lost("header sector fails its check")),
		Entry("its file lacks its last byte", func() func() {
			b := take()
			put(b[:len(b)-1])
			return func() { put(b) }
		}, lost("bytes, but its header says")),
	}

	DescribeTable(
		"Should open, take writes, and keep every file, and read the samples again "+
			"once the part reads",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			files := r.segments("1", "2", "3")
			r.close(ctx)
			heal := damage()
			r.open(ctx)
			Eventually(r.failures).Should(ContainElement(readError(cause)))
			Expect(r.write(ctx, 20)).To(Succeed())
			Expect(r.read(ctx)).Error().To(readError(cause))
			Expect(r.delete(ctx, 11, 12)).To(readError(cause))
			Expect(r.write(ctx, 11)).To(readError(cause))
			r.switchLog(ctx)
			Expect(r.write(ctx, 21)).To(Succeed())
			Expect(r.segments("1", "2", "3")).To(ContainElements(files))
			// A disk that fails each read of a part also fails the part of the switch.
			Expect(r.failures()).To(HaveEach(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				cause,
			)))
			heal()
			r.switchLog(ctx)
			failed := len(r.failures())
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12, 20, 21}))
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12, 20, 21}))
			Expect(r.failures()).To(HaveLen(failed))
		},
		entries,
	)

	DescribeTable(
		"Should list each key, and send the error of the part to the error handler",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			r.close(ctx)
			heal := damage()
			r.open(ctx)
			Eventually(r.failures).Should(ContainElement(readError(cause)))
			failed := len(r.failures())
			Expect(r.db.Keys()).To(ContainElements(
				HaveField("Key", cesium.ChannelKey(1)),
				HaveField("Key", cesium.ChannelKey(2)),
			))
			Expect(r.failures()[failed:]).To(SatisfyAll(
				Not(BeEmpty()),
				HaveEach(readError(cause)),
			))
			heal()
		},
		entries,
	)

	DescribeTable(
		"Should refuse an open whose log holds a delete of samples in the part, and "+
			"pass once the part reads",
		func(ctx SpecContext, damage func() (heal func()), cause types.GomegaMatcher) {
			Expect(r.write(ctx, 20)).To(Succeed())
			Expect(r.delete(ctx, 11, 12)).To(Succeed())
			r.close(ctx)
			heal := damage()
			Expect(r.tryOpen(ctx)).Error().To(readError(cause))
			heal()
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 12, 20}))
		},
		entries,
	)

	It("Should take a write before the samples of the part, and report it as a change "+
		"of the history", func(ctx SpecContext) {
		r.close(ctx)
		r.fail(partFile)
		r.open(ctx)
		cause := readError(MatchError(errPartRead))
		Eventually(r.failures).Should(ContainElement(cause))
		failed := len(r.failures())
		changes := observeHistory(r.db)
		Expect(r.write(ctx, 5)).To(Succeed())
		Expect(r.failures()[failed:]).To(ContainElement(cause))
		var first, second cesium.HistoryChange
		Eventually(changes).Should(Receive(&first))
		Eventually(changes).Should(Receive(&second))
		start := 5 * telem.SecondTS
		Expect([]cesium.HistoryChange{first, second}).To(ConsistOf(
			historyChange(cesium.HistoryAdded, 1, start, start+1),
			historyChange(cesium.HistoryAdded, 2, start, start+1),
		))
		r.fail("")
		Expect(r.read(ctx)).To(Equal([]int64{5, 10, 11, 12}))
	})

	It(
		"Should write and delete the samples of a channel whose part range starts "+
			"with a part that no switch could read, and fail its reads until the part "+
			"reads",
		func(ctx SpecContext) {
			// inHead returns the channel of key in the newest head that reads whole.
			inHead := func(key uint32) *state.Channel {
				GinkgoHelper()
				var s *state.Snapshot
				Eventually(func() *state.Snapshot {
					_, s = readNewest(r.FS)
					return s
				}).ShouldNot(BeNil())
				i := slices.IndexFunc(
					s.Channels,
					func(ch *state.Channel) bool { return ch.Key == key },
				)
				Expect(i).To(BeNumerically(">=", 0))
				return s.Channels[i]
			}
			// partAfter switches until a part past after holds a sample of key. A head
			// of switchLog can come from a switch that an earlier call asked for.
			partAfter := func(key uint32, after uint64) {
				GinkgoHelper()
				for range 3 {
					r.switchLog(ctx)
					if inHead(key).Newest > after {
						return
					}
				}
				Fail("no part holds the newest sample of the key")
			}
			// The first part with a sample of switchLog holds none of channel 1.
			partAfter(100, 0)
			bad := inHead(100).Oldest
			Expect(r.write(ctx, 20)).To(Succeed())
			partAfter(1, bad)
			Expect(bad).To(BeNumerically(">", inHead(1).Oldest))
			r.close(ctx)
			r.fail(checkpoint.PartName(bad))
			r.open(ctx)
			Expect(r.delete(ctx, 10, 13)).To(Succeed())
			r.switchLog(ctx)
			Expect(inHead(1).Oldest).To(Equal(bad))
			r.reopen(ctx)
			Expect(r.read(ctx)).Error().To(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				MatchError(ContainSubstring(checkpoint.PartName(bad))),
			))
			Expect(r.write(ctx, 11)).To(Succeed())
			Expect(r.delete(ctx, 20, 21)).To(Succeed())
			r.fail("")
			Expect(r.read(ctx)).To(Equal([]int64{11}))
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{11}))
		},
	)
})

var _ = Describe("Repair of a part that does not read", func() {
	var r *partRoot
	BeforeEach(func(ctx SpecContext) { r = createPartRoot(ctx) })
	repair := func(
		ctx context.Context,
		confirm func(cesium.Report) bool,
	) (cesium.Report, error) {
		return cesium.Repair(
			ctx,
			"",
			confirm,
			cesium.WithFS(r.unreadFS), heldIdentity(r.unreadFS),
			cesium.WithClock(r.clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
		)
	}
	// segs returns the segment files of channels 1, 2, and 3.
	segs := func() []string {
		GinkgoHelper()
		return slices.DeleteFunc(r.segments("1", "2", "3"), func(name string) bool {
			return !strings.Contains(name, ".seg")
		})
	}

	DescribeTable(
		"Should list the files of the part and the read error before it asks, write "+
			"nothing when declined, and once confirmed delete no file and open with "+
			"every sample that the part does not hold, no deleted sample, and no status",
		func(ctx SpecContext, damage func(), reason string, damaged []string) {
			Expect(r.write(ctx, 20, 21)).To(Succeed())
			// The delete cuts a segment that the part holds and one that it does not.
			Expect(r.delete(ctx, 11, 21)).To(Succeed())
			before := segs()
			r.close(ctx)
			damage()
			Expect(r.tryOpen(ctx)).Error().To(MatchError(cesium.ErrPartReadFailed))
			files := snapshotFS(r.FS)
			var listed cesium.Report
			rep := MustSucceed(repair(ctx, func(rep cesium.Report) bool {
				listed = rep
				return false
			}))
			Expect(rep.Repaired).To(BeFalse())
			Expect(snapshotFS(r.FS)).To(Equal(files))
			Expect(listed.BadParts).To(ConsistOf(SatisfyAll(
				HaveField("ID", uint64(1)),
				HaveField("Reason", ContainSubstring(reason)),
			)))
			Expect(listed.BadFrames).To(BeEmpty())
			// The part holds the sealed segments of channels 1, 2, and 3.
			Expect(listed.Unrecovered).To(ContainElements(
				HaveField("Key", cesium.ChannelKey(1)),
				HaveField("Key", cesium.ChannelKey(2)),
				HaveField("Key", cesium.ChannelKey(3)),
			))
			rep = MustSucceed(repair(ctx, func(cesium.Report) bool { return true }))
			Expect(rep.Repaired).To(BeTrue())
			name := ""
			if len(damaged) > 0 {
				name = damaged[0] + ".damaged"
			}
			Expect(rep.BadParts).To(ConsistOf(HaveField("Name", name)))
			Expect(rep.Unrecovered).To(HaveLen(len(listed.Unrecovered)))
			for _, f := range rep.Unrecovered {
				Expect(f.Name).To(HaveSuffix(".unrecovered"))
				Expect(r.Exists(f.Name)).To(BeTrue())
			}
			// No telemetry file is gone: each one keeps its name or is set aside.
			after := strings.Join(segs(), "\n")
			for _, name := range before {
				Expect(after).To(ContainSubstring(name))
			}
			// The file of the part keeps its bytes under its new name, also after the
			// orphan pass of each later open.
			kept := func() {
				GinkgoHelper()
				root := snapshotFS(r.FS)
				for _, name := range damaged {
					Expect(root).To(HaveKeyWithValue(name+".damaged", files[name]))
				}
			}
			kept()
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{21}))
			r.switchLog(ctx)
			r.reopen(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{21}))
			Expect(r.failures()).To(BeEmpty())
			kept()
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(HaveField("Repaired", BeFalse()))
		},
		Entry(
			"the disk fails each read of it",
			func() { r.fail(partFile) },
			errPartRead.Error(),
			[]string{partFile},
		),
		Entry(
			"its file is missing",
			func() { Expect(r.Remove(partFile)).To(Succeed()) },
			"part 1 is missing",
			nil,
		),
	)

	DescribeTable("Should not list a part, and open with it, when only its first",
		func(ctx SpecContext, fail func(), left func() int) {
			r.close(ctx)
			fail()
			Expect(repair(ctx, func(cesium.Report) bool {
				Fail("a repair of a root that opens asks")
				return false
			})).To(SatisfyAll(
				HaveField("BadParts", BeEmpty()),
				HaveField("Repaired", BeFalse()),
			))
			Expect(left()).To(BeZero())
			fail()
			r.open(ctx)
			Expect(r.read(ctx)).To(Equal([]int64{10, 11, 12}))
			Expect(left()).To(BeZero())
			Expect(r.failures()).To(BeEmpty())
		},
		Entry(
			"read fails",
			func() { r.failReads(partFile, 1) },
			func() int { return r.readsLeft() },
		),
		Entry(
			"open fails",
			func() { r.failOpens(partFile, 1) },
			func() int { return r.opensLeft() },
		),
	)

	DescribeTable("Should set aside a part with the error as the reason when",
		func(ctx SpecContext, fail func(), left func() int, reason error) {
			r.close(ctx)
			files := snapshotFS(r.FS)
			fail()
			rep := MustSucceed(repair(ctx, func(cesium.Report) bool { return true }))
			Expect(left()).To(BeZero())
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadParts).To(ConsistOf(SatisfyAll(
				HaveField("ID", uint64(1)),
				HaveField("Name", partFile+".damaged"),
				HaveField("Reason", ContainSubstring(reason.Error())),
			)))
			Expect(snapshotFS(r.FS)).To(
				HaveKeyWithValue(partFile+".damaged", files[partFile]),
			)
		},
		Entry(
			"its first two opens fail",
			func() { r.failOpens(partFile, 2) },
			func() int { return r.opensLeft() },
			errPartOpen,
		),
		Entry(
			"its first two reads fail",
			func() { r.failReads(partFile, 2) },
			func() int { return r.readsLeft() },
			errPartRead,
		),
	)
})

var _ = Describe("Repair of a damaged tail over parts", func() {
	DescribeTable("Should cut the samples of each key that parts hold",
		func(ctx SpecContext, writes []telem.Series, kept int64) {
			// Files of 4096 bytes hold 512 stamps. A commit after a full file starts a
			// segment in a new file.
			db := openSizedPartedDB(ctx, true, 4096*telem.Byte)
			keys := []cesium.ChannelKey{clock1, data1}
			chs := append(
				withIndex(clock1, data1, writes[0].DataType),
				testutil.Channel{
					Key:      clock2,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
			)
			stamp := telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    stamp,
				Channels: keys,
				Clock:    clock1,
				Types:    testutil.Types(chs...),
			}))
			// The writer stays open until the crash, so the switches keep the
			// segments that it holds open.
			DeferCleanup(func(ctx SpecContext) { Expect(w.Close(ctx)).To(Succeed()) })
			for _, data := range writes {
				stamps := make([]telem.TimeStamp, data.Len())
				for i := range stamps {
					stamps[i] = stamp
					stamp += telem.MillisecondTS
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					keys,
					[]telem.Series{telem.NewSeries(stamps), data},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(w.Sync(ctx)).To(Succeed())
			db.catchUp()
			// Writes of another channel give the switches their log entries, and the
			// parts then hold the sealed segments of keys.
			for i := range 2 {
				db.switchHead()
				Expect(write(ctx, db.DB, slot(i+1), telem.UnaryFrame(
					clock2,
					telem.NewSeriesV(slot(i+1)),
				), chs...)).To(Succeed())
			}
			db.switchHead()
			// The database can remove a file that the copy listed, so a copy that fails
			// starts again.
			var crash xfs.FS
			Eventually(func() error {
				crash = xfs.NewMem()
				return xfs.CopyDir(db.fs, crash, "")
			}).Should(Succeed())
			// The open segment of the clock is shorter than a block, so a crash that
			// loses its file loses all of its samples.
			dir := channelKeyToPath(clock1)
			var segs []string
			for _, info := range MustSucceed(crash.List(dir)) {
				if strings.HasSuffix(info.Name(), ".seg") {
					segs = append(segs, info.Name())
				}
			}
			slices.Sort(segs)
			f := MustSucceed(crash.Open(path.Join(dir, segs[len(segs)-1]), os.O_RDWR))
			Expect(MustSucceed(f.Stat()).Size()).To(BeNumerically("<", 4096))
			Expect(f.Truncate(0)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			var reported []error
			re := mustOpenDBOnFS(
				ctx,
				crash,
				cesium.WithFileSizeCap(4096*telem.Byte),
				cesium.WithPartSize(telem.Byte),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			)
			Expect(reported).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("dropped the samples of key %d", data1)),
				MatchError(ContainSubstring("dropped the samples of key %d", clock1)),
			)), "%v", reported)
			for _, key := range keys {
				fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, key))
				Expect(fr.Get(key).Len()).To(Equal(kept))
			}
		},
		// The cut starts at the open segment of the clock, inside the one segment of
		// data1, so its left cut takes the last stamp of the segment before.
		Entry("when the stamp before the cut is in a part",
			[]telem.Series{
				telem.NewSeries(make([]uint8, 512)),
				telem.NewSeries(make([]uint8, 88)),
			},
			int64(512)),
		// Each sample fills a file, so the parts hold each sealed segment of data1.
		Entry(
			"when the samples to cut are in parts",
			slices.Repeat(
				[]telem.Series{telem.NewSeriesV(strings.Repeat("x", 5000))},
				10,
			),
			int64(0),
		),
	)
})
