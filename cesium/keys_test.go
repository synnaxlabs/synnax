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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Keys", func() {
	It("Should list each channel with its size, each deleted channel whose files "+
		"stay, and each virtual channel directory, in key order", func(ctx SpecContext) {
		mem := xfs.NewMem()
		virtual := GenerateChannelKey()
		Expect(oldlayout.Write(mem, oldlayout.Key{Channel: oldlayout.Channel{
			Key: virtual, Virtual: true, DataType: telem.StringT,
		}})).To(Succeed())
		db := mustOpenDBOnFS(ctx, mem)
		index, data, deleted := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		writeSamples(ctx, db, 1, index, data)
		// An open writer of the deleted key holds the removal of its files, which
		// otherwise can end before Keys runs.
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    10 * telem.SecondTS,
			Channels: []cesium.ChannelKey{deleted},
			Clock:    deleted,
			Types:    map[cesium.ChannelKey]telem.DataType{deleted: telem.TimestampT},
		}))
		mustWrite(ctx, w, telem.UnaryFrame(deleted, telem.NewSeriesSecondsTSV(10)))
		mustCommit(ctx, w)
		Expect(db.Delete([]cesium.ChannelKey{deleted})).To(Succeed())
		keys := MustSucceed(db.Keys())
		Expect(lo.Map(keys, func(k cesium.StoredKey, _ int) cesium.ChannelKey {
			return k.Key
		})).To(Equal([]cesium.ChannelKey{virtual, index, data, deleted}))
		Expect(keys[0]).To(Equal(cesium.StoredKey{Key: virtual}))
		for _, k := range keys[1:3] {
			Expect(k.Size).To(BeNumerically(">", 0))
			Expect(k.Deleted).To(BeFalse())
		}
		Expect(keys[3]).To(Equal(cesium.StoredKey{Key: deleted, Deleted: true}))
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(db.Keys).Should(HaveLen(3))
	})

	It(
		"Should end a Delete, and list a key whose files stay as not deleted, when "+
			"the removal of those files fails on the one thread that the Delete waits for",
		func(ctx SpecContext) {
			disk := fstestutil.Intercept(xfs.NewMem())
			serial := newBrkSerial()
			DeferCleanup(serial.stop)
			errs := &errorLog{}
			db := mustOpenDBOnFS(
				ctx,
				disk,
				errs.handler(),
				cesium.WithExecutor(serial.run),
			)
			index, data, other := GenerateChannelKey(), GenerateChannelKey(),
				GenerateChannelKey()
			writeSamples(ctx, db, 1, index, data)
			writeSamples(ctx, db, 1, other)
			read := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(read.SeekFirst(ctx)).To(BeTrue())
			held, freed := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(freed) })
			DeferCleanup(free)
			disk.Add(func(c *fstestutil.Call) bool {
				return c.Op == fstestutil.OpRemove && c.Path == channelKeyToPath(data)
			}, func(*fstestutil.Call, func() error) error {
				close(held)
				<-freed
				return errRemoveRefused
			})
			// The call holds the directory of data, so its removal comes after it.
			Expect(read.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				deleteKeys(db, data)
				return nil
			})).To(BeTrue())
			Eventually(held).Should(BeClosed())
			Expect(db.Keys()).
				To(ContainElement(cesium.StoredKey{Key: data, Deleted: true}))
			waiting, deleted := serial.waiting(), make(chan error, 1)
			go func() { deleted <- db.Delete([]cesium.ChannelKey{other}) }()
			// The Delete holds the lock of the keys once its log step waits for the
			// thread.
			Eventually(serial.waiting).Should(BeNumerically(">", waiting))
			free()
			Eventually(deleted).Should(Receive(BeNil()))
			Eventually(db.Keys).Should(ContainElement(cesium.StoredKey{Key: data}))
			Expect(errs.sent()).To(ConsistOf(beMarked(cesium.ErrRemoveFailed)))
			Expect(read.Close()).To(Succeed())
		},
	)

	It("Should list a skipped directory once after its removal fails, and once while "+
		"a second Delete removes it", func(ctx SpecContext) {
		disk := fstestutil.Intercept(xfs.NewMem())
		skipped := GenerateChannelKey()
		dir := MustSucceed(disk.Sub(channelKeyToPath(skipped)))
		Expect(xfs.WriteFile(dir, "1.domain", []byte("12345"))).To(Succeed())
		db := mustOpenDBOnFS(ctx, disk, cesium.WithErrorHandler(func(error) {}))
		removal := func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpRemove && c.Path == channelKeyToPath(skipped)
		}
		refuse := disk.Add(removal, func(*fstestutil.Call, func() error) error {
			return errRemoveRefused
		})
		Expect(db.Delete([]cesium.ChannelKey{skipped})).To(Succeed())
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{skipped})).
			To(beMarked(cesium.ErrRemoveFailed))
		Expect(db.Keys()).To(Equal([]cesium.StoredKey{{Key: skipped}}))
		refuse.Stop()
		gate := disk.Hold(removal)
		Expect(db.Delete([]cesium.ChannelKey{skipped})).To(Succeed())
		Eventually(gate.Held).Should(BeClosed())
		Expect(db.Keys()).To(Equal([]cesium.StoredKey{{Key: skipped, Deleted: true}}))
		gate.Release()
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{skipped})).To(Succeed())
		Expect(db.Keys()).To(BeEmpty())
	})

	It("Should list a channel directory that Open skipped, with the size of its files",
		func(ctx SpecContext) {
			mem := xfs.NewMem()
			skipped := GenerateChannelKey()
			dir := MustSucceed(mem.Sub(channelKeyToPath(skipped)))
			Expect(xfs.WriteFile(dir, "1.domain", []byte("12345"))).To(Succeed())
			db := openDBOnFS(ctx, mem, cesium.WithErrorHandler(func(error) {}))
			Expect(db.Keys()).To(Equal([]cesium.StoredKey{{Key: skipped, Size: 5}}))
			Expect(db.Close(ctx)).To(Succeed())
		})

	const key cesium.ChannelKey = 1
	index := oldlayout.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
	// lost is one old pointer, which takes 26 bytes of the index file.
	lost := []oldlayout.Pointer{{
		TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
		File:      1,
		Size:      24,
	}}
	// sizeAfter converts fs, opens it once more, and returns the size of key, which is
	// the same after both opens.
	sizeAfter := func(ctx SpecContext, fs xfs.FS) telem.Size {
		GinkgoHelper()
		sizes := make([]telem.Size, 0, 2)
		for range 2 {
			db, closeDB := openConverted(
				ctx, fs, cesium.WithErrorHandler(func(error) {}),
			)
			keys := MustSucceed(db.Keys())
			Expect(keys).To(HaveLen(1))
			Expect(keys[0].Key).To(Equal(key))
			sizes = append(sizes, keys[0].Size)
			closeDB()
		}
		Expect(sizes[1]).To(Equal(sizes[0]))
		return sizes[0]
	}

	DescribeTable("Should give a converted channel with no samples the size of the "+
		"files that can hold some", func(
		ctx SpecContext,
		old oldlayout.Key,
		size telem.Size,
	) {
		mem := xfs.NewMem()
		old.Channel = index
		Expect(oldlayout.Write(mem, old)).To(Succeed())
		Expect(sizeAfter(ctx, mem)).To(Equal(size))
	},
		Entry("when no writer opened it", oldlayout.Key{}, telem.Size(0)),
		Entry("when a writer opened it and wrote nothing",
			oldlayout.Key{Counter: 1, Files: map[uint16][]byte{1: {}}},
			telem.Size(0)),
		Entry("when no pointer names the bytes of its data file",
			oldlayout.Key{Counter: 1, Files: map[uint16][]byte{1: make([]byte, 16)}},
			telem.Size(16)),
		Entry("when its index file is cut inside its one pointer",
			oldlayout.Key{
				Counter:   1,
				Files:     map[uint16][]byte{1: make([]byte, 16)},
				Leftovers: map[string][]byte{"index.domain": make([]byte, 5)},
			},
			telem.Size(21)),
		Entry("when only the cut index file has bytes",
			oldlayout.Key{
				Counter:   1,
				Files:     map[uint16][]byte{1: {}},
				Leftovers: map[string][]byte{"index.domain": make([]byte, 5)},
			},
			telem.Size(5)),
		Entry("when a pointer names the bytes of a data file that is empty",
			oldlayout.Key{
				Counter:  1,
				Pointers: lost,
				Files:    map[uint16][]byte{1: {}},
			},
			telem.Size(26)),
		Entry("when a pointer names the bytes of a data file that is missing",
			oldlayout.Key{Counter: 1, Pointers: lost}, telem.Size(26)),
		Entry("when an old compaction left a file",
			oldlayout.Key{Leftovers: map[string][]byte{"1.domain_temp": {1, 2, 3}}},
			telem.Size(3)),
		Entry("when its meta.json is damaged",
			oldlayout.Key{Leftovers: map[string][]byte{"meta.json": {'{'}}},
			telem.Size(1)),
		Entry("when its directory holds one unknown byte",
			oldlayout.Key{Leftovers: map[string][]byte{"unknown": {1}}},
			telem.Size(1)),
	)

	It("Should count the bytes of a data file whose index file is missing",
		func(ctx SpecContext) {
			mem := xfs.NewMem()
			Expect(oldlayout.Write(mem, oldlayout.Key{
				Channel: index,
				Counter: 1,
				Files:   map[uint16][]byte{1: make([]byte, 16)},
			})).To(Succeed())
			Expect(mem.Remove("1/index.domain")).To(Succeed())
			Expect(sizeAfter(ctx, mem)).To(Equal(telem.Size(16)))
		})

	DescribeTable("Should give a converted channel with an unread old file a size "+
		"above zero", func(ctx SpecContext, ch oldlayout.Channel, unread string) {
		mem := xfs.NewMem()
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
		Expect(oldlayout.Write(mem, oldlayout.Key{
			Channel: ch,
			Counter: 1,
			Pointers: []oldlayout.Pointer{{
				TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
				File:      1,
				Size:      uint32(len(stamps.Data)),
			}},
			Files: map[uint16][]byte{1: stamps.Data},
		})).To(Succeed())
		size := sizeAfter(ctx, unsteadyFS{FS: mem, name: "1/" + unread})
		Expect(size).To(BeNumerically(">=", len(stamps.Data)))
	},
		Entry("when it is the index file of an index", index, "index.domain"),
		Entry("when it is the data file of an index", index, "1.domain"),
	)

	DescribeTable("Should give each channel a size above zero when an old file of a "+
		"channel or of its index is unread", func(ctx SpecContext, unread string) {
		mem := xfs.NewMem()
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
		pointers := []oldlayout.Pointer{{
			TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
			File:      1,
			Size:      uint32(len(stamps.Data)),
		}}
		data := oldlayout.Channel{Key: 2, Index: key, DataType: telem.Int64T}
		for _, ch := range []oldlayout.Channel{index, data} {
			Expect(oldlayout.Write(mem, oldlayout.Key{
				Channel:  ch,
				Counter:  1,
				Pointers: pointers,
				Files:    map[uint16][]byte{1: stamps.Data},
			})).To(Succeed())
		}
		for range 2 {
			db, closeDB := openConverted(
				ctx,
				unsteadyFS{FS: mem, name: unread},
				cesium.WithErrorHandler(func(error) {}),
			)
			keys := MustSucceed(db.Keys())
			Expect(keys).To(HaveLen(2))
			for _, k := range keys {
				Expect(k.Size).To(BeNumerically(">=", len(stamps.Data)))
			}
			closeDB()
		}
	},
		Entry("when it is the index file of the index", "1/index.domain"),
		Entry("when it is the data file of the index", "1/1.domain"),
		Entry("when it is the index file of the channel", "2/index.domain"),
		Entry("when it is the data file of the channel", "2/1.domain"),
	)

	It("Should return ErrDBClosed once the DB is closed", func(ctx SpecContext) {
		db := openDBOnFS(ctx, xfs.NewMem())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Keys()).Error().To(MatchError(cesium.ErrDBClosed))
	})
})
