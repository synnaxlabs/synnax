// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// oldKey returns the directory of ch, whose index is the channel index, in the layout
// of v0.62, with one domain that holds data at stamps.
func oldKey(
	ch, index channel.Channel,
	stamps []telem.TimeStamp,
	data []byte,
) oldlayout.Key {
	return oldlayout.Key{
		Channel: oldlayout.Channel{
			Name:     ch.Handle,
			DataType: ch.DataType,
			Key:      uint32(ch.Key()),
			Index:    uint32(index.Key()),
			IsIndex:  ch.Key() == index.Key(),
			Version:  3,
		},
		Counter: 1,
		Files:   map[uint16][]byte{1: data},
		Pointers: []oldlayout.Pointer{{
			Start: stamps[0],
			End:   stamps[len(stamps)-1] + 1,
			File:  1,
			Size:  uint32(ch.DataType.Density().Size(int64(len(stamps)))),
		}},
	}
}

// storedSample is one output of a calculation.
type storedSample struct {
	stamp telem.TimeStamp
	value float32
}

// converted is a store of v0.62 after its update, with a calculation that adds two
// channels on one clock and one on another.
type converted struct {
	iterator *iterator.Service
	calc     channel.Channel
	// clock is the clock of the calculation's primary.
	clock channel.Channel
}

// oldStore is a store of v0.62 before its update.
type oldStore struct {
	disk *fs.MemFS
	kv   *vfs.MemFS
	// primary is the channel that times the calculation, and clock is its clock.
	primary, clock channel.Channel
}

// writeOld writes a store with the clock of the primary at fast, and the other clock at
// slow. Sample i of the primary, from 1, is 1000*i, and that of the others is 100*i and
// 10*i.
func writeOld(ctx context.Context, fast, slow []telem.TimeStamp) oldStore {
	GinkgoHelper()
	// The channels keep their records over the update, as on a real Core.
	kv := vfs.NewCrashableMem()
	first := testutil.NewNode(ctx, distribution.LayerConfig{
		Storage: DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{KVFS: kv},
		)).Layer,
	})
	// A Core before v0.63 records no identity of its Cesium database.
	Expect(first.Storage.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
	_, firstChannels, _ := openServices(ctx, first)
	create := func(ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(first.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return firstChannels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	index := func(name string) channel.Channel {
		GinkgoHelper()
		return create(channel.Channel{
			Handle: name, DataType: telem.TimestampT,
		})
	}
	data := func(name string) channel.Channel {
		GinkgoHelper()
		return create(channel.Channel{
			Handle: name, DataType: telem.Float32T,
		})
	}
	fastTime, slowTime := index("fast_time"), index("slow_time")
	samples := func(n int, step float32) []byte {
		vs := make([]float32, n)
		for i := range vs {
			vs[i] = step * float32(i+1)
		}
		return telem.NewSeries(vs).Data
	}
	disk, primary := fs.NewMem(), data("fast")
	Expect(oldlayout.Write(
		MustSucceed(disk.Sub("cesium")),
		oldKey(fastTime, fastTime, fast, telem.NewSeries(fast).Data),
		oldKey(primary, fastTime, fast, samples(len(fast), 1000)),
		oldKey(data("other"), fastTime, fast, samples(len(fast), 100)),
		oldKey(slowTime, slowTime, slow, telem.NewSeries(slow).Data),
		oldKey(data("slow"), slowTime, slow, samples(len(slow), 10)),
	)).To(Succeed())
	return oldStore{disk: disk, kv: kv, primary: primary, clock: fastTime}
}

// openConverted opens the store that writeOld writes with fast and slow, as a Core of
// today does.
func openConverted(ctx context.Context, fast, slow []telem.TimeStamp) converted {
	GinkgoHelper()
	old := writeOld(ctx, fast, slow)
	store := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{
			TSFS: old.disk,
			KVFS: old.kv.CrashClone(vfs.CrashCloneCfg{
				UnsyncedDataPercent: 100,
				RNG:                 rand.New(rand.NewPCG(1, 2)),
			}),
		},
	))
	Expect(store.TS.Identity().Converted).To(BeTrue())
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	iteratorSvc, channelSvc, calcSvc := openServices(ctx, node)
	return converted{
		iterator: iteratorSvc,
		clock:    old.clock,
		calc: MustSucceed(calctestutil.Creator{
			DB: node.DB, Channel: channelSvc, Calculation: calcSvc,
		}.Create(ctx, calctestutil.Calculation{
			Handle:     "sum",
			Expression: "return fast + other + slow",
			Primary:    new(old.primary.Key()),
		})),
	}
}

// read returns the outputs of the calculation in the order of their values, which rise
// in the order of the stored samples. The read also asks for the channels of with.
func (c converted) read(
	ctx context.Context,
	chunk int64,
	forward bool,
	with ...channel.Key,
) ([]storedSample, error) {
	GinkgoHelper()
	var outputs []storedSample
	iter := MustSucceed(c.iterator.Open(ctx, iterator.Config{
		Keys:      append([]channel.Key{c.calc.Key()}, with...),
		Bounds:    telem.TimeRangeMax,
		ChunkSize: chunk,
	}))
	move := iter.Next
	if forward {
		Expect(iter.SeekFirst()).To(BeTrue())
	} else {
		Expect(iter.SeekLast()).To(BeTrue())
		move = iter.Prev
	}
	for move(iterator.AutoSpan) {
		fr := iter.Value()
		series := fr.Get(c.calc.Key()).Series
		if len(series) == 0 {
			continue
		}
		at := merged(stampsOf(fr, c.calc.Key()).Series).Unmarshal[telem.TimeStamp]()
		values := merged(series).Unmarshal[float32]()
		Expect(at).To(HaveLen(len(values)))
		for i, v := range values {
			outputs = append(outputs, storedSample{at[i], v})
		}
	}
	err := errors.Join(iter.Error(), iter.Close())
	slices.SortFunc(outputs, func(a, b storedSample) int {
		return cmp.Compare(a.value, b.value)
	})
	return outputs, err
}

// A store can hold stamps that a writer of today refuses: v0.62 stores stamps that
// repeat, and releases before it store stamps that fall. An update converts both.
var _ = Describe("Converted stamps that repeat or fall", func() {
	DescribeTable(
		"Should give each stored sample of a primary that repeats a stamp its "+
			"output, 1ns after the one before it",
		func(ctx SpecContext, chunk int64, forward bool) {
			fast := stampsAt(1, 2, 3, 4, 5, 5, 5, 8, 9, 10)
			c := openConverted(ctx, fast, stampsAt(1, 5, 5, 9))
			Expect(c.read(ctx, chunk, forward)).To(Equal([]storedSample{
				{1 * telem.SecondTS, 1110},
				{2 * telem.SecondTS, 2210},
				{3 * telem.SecondTS, 3310},
				{4 * telem.SecondTS, 4410},
				{5 * telem.SecondTS, 5530},
				{5*telem.SecondTS + 1, 6630},
				{5*telem.SecondTS + 2, 7730},
				{8 * telem.SecondTS, 8830},
				{9 * telem.SecondTS, 9940},
				{10 * telem.SecondTS, 11040},
			}))
		},
		func(chunk int64, forward bool) string {
			if forward {
				return fmt.Sprintf("from its start, in chunks of %d", chunk)
			}
			return fmt.Sprintf("back from its end, in chunks of %d", chunk)
		},
		Entry(nil, int64(1), true),
		Entry(nil, int64(2), true),
		Entry(nil, int64(3), true),
		Entry(nil, int64(100), true),
		Entry(nil, int64(1), false),
		Entry(nil, int64(2), false),
		Entry(nil, int64(3), false),
		Entry(nil, int64(100), false),
	)

	DescribeTable("Should keep a run of equal stamps whole in a read of a count",
		func(ctx SpecContext, newest bool, expected []telem.TimeStamp) {
			c := openConverted(ctx, stampsAt(1, 2, 2, 3, 3, 4), stampsAt(1))
			keys := channel.Keys{c.clock.Key()}
			iter := MustSucceed(c.iterator.Open(ctx, iterator.Config{
				Keys:      keys,
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 1,
			}))
			read := iter.ReadOldest
			if newest {
				read = iter.ReadNewest
			}
			var stamps []telem.TimeStamp
			for _, fr := range read(2, keys, keys) {
				for _, s := range fr.Get(keys[0]).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(iter.Close()).To(Succeed())
			Expect(stamps).To(Equal(expected))
		},
		Entry("the newest", true, stampsAt(3, 3, 4)),
		Entry("the oldest", false, stampsAt(1, 2, 2)),
	)

	It("Should give the same outputs at the stored stamps in a read that holds the "+
		"clock too, and 1ns apart in a read that does not", func(ctx SpecContext) {
		c := openConverted(ctx, stampsAt(1, 5, 5, 5, 8), stampsAt(1, 5))
		Expect(c.read(ctx, 100, true, c.clock.Key())).To(Equal([]storedSample{
			{1 * telem.SecondTS, 1110},
			{5 * telem.SecondTS, 2220},
			{5 * telem.SecondTS, 3320},
			{5 * telem.SecondTS, 4420},
			{8 * telem.SecondTS, 5520},
		}))
		Expect(c.read(ctx, 100, true)).To(Equal([]storedSample{
			{1 * telem.SecondTS, 1110},
			{5 * telem.SecondTS, 2220},
			{5*telem.SecondTS + 1, 3320},
			{5*telem.SecondTS + 2, 4420},
			{8 * telem.SecondTS, 5520},
		}))
	})

	It("Should read stamps that fall once the check of the converted data has cut the "+
		"samples below them, and fail only with the error of storage before", func(
		ctx SpecContext,
	) {
		c := openConverted(
			ctx,
			stampsAt(1, 2, 3, 5, 4, 6, 7, 8, 9, 10),
			stampsAt(1, 5, 4, 9),
		)
		Eventually(func(g Gomega) {
			outputs, err := c.read(ctx, 2, true)
			if err != nil {
				Expect(err).To(MatchError(ContainSubstring("are not in order")))
			}
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(outputs).To(Equal([]storedSample{
				{1 * telem.SecondTS, 1110},
				{2 * telem.SecondTS, 2210},
				{3 * telem.SecondTS, 3310},
				{5 * telem.SecondTS, 4420},
				{6 * telem.SecondTS, 6620},
				{7 * telem.SecondTS, 7720},
				{8 * telem.SecondTS, 8820},
				{9 * telem.SecondTS, 9940},
				{10 * telem.SecondTS, 11040},
			}))
		}).Should(Succeed())
	})
})
