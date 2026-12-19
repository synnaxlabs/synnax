// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oldlayout_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// virtualMeta is meta.json of a virtual channel as v0.62.0 writes it: meta.Create
// encodes the channel through a tmp file and a rename, and the virtual DB writes no
// other file in the directory.
const virtualMeta = `{"name":"virtual","data_type":"string","key":8,"index":0,` +
	`"is_index":false,"virtual":true,"concurrency":0,"version":3}`

var virtualChannel = oldlayout.Channel{
	Name:     "virtual",
	DataType: telem.StringT,
	Key:      8,
	Virtual:  true,
	Version:  3,
}

var _ = Describe("Check: the old layout against v0.62.0 and the old open path", func() {
	// roundTrip requires that the writer writes again, byte for byte, the root that
	// the old open path left in fs, other than its delete-intents.
	roundTrip := func(fs xfs.FS) {
		GinkgoHelper()
		want := files(fs)
		delete(want, "delete-intents")
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, MustSucceed(oldlayout.Read(fs))...)).To(Succeed())
		Expect(files(mem)).To(Equal(want))
	}
	// createPair creates an index 1 and an int64 channel 2 that it times.
	createPair := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: 2, Index: 1, DataType: telem.Int64T},
		)).To(Succeed())
	}
	// writeSeconds writes the samples at each of seconds to 1 and 2 in one commit of
	// one writer, with the second as the int64 value.
	writeSeconds := func(ctx context.Context, db *cesium.DB, seconds ...int) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			stamps[i], values[i] = telem.TimeStamp(s)*telem.SecondTS, int64(s)
		}
		keys := []cesium.ChannelKey{1, 2}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    1,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}

	It("Should read a root of v0.62.0 that holds a virtual channel, whose directory "+
		"holds only meta.json", func() {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("three-samples")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		sub := MustSucceed(mem.Sub("8"))
		Expect(xfs.WriteFile(sub, "meta.json", []byte(virtualMeta))).To(Succeed())
		got := MustSucceed(oldlayout.Read(mem))
		Expect(got).To(HaveLen(3))
		Expect(got[2].Channel).To(Equal(virtualChannel))
		Expect(got[2].Pointers).To(BeEmpty())
		Expect(got[2].Files).To(BeEmpty())
		Expect(got[2].Leftovers).To(BeEmpty())
	})

	It("Should read the empty counter.domain of a channel with no data file, as "+
		"v0.62.0 opens it with a count of zero", func() {
		mem := xfs.NewMem()
		keys := MustSucceed(oldlayout.Read(fixture("three-samples")))
		Expect(oldlayout.Write(mem, keys...)).To(Succeed())
		sub := MustSucceed(mem.Sub("4"))
		Expect(xfs.WriteFile(sub, "meta.json", []byte(
			`{"name":"empty","data_type":"int64","key":4,"index":1,`+
				`"is_index":false,"virtual":false,"concurrency":0,"version":3}`,
		))).To(Succeed())
		Expect(xfs.WriteFile(sub, "counter.domain", nil)).To(Succeed())
		Expect(xfs.WriteFile(sub, "index.domain", nil)).To(Succeed())
		got := MustSucceed(oldlayout.Read(mem))
		Expect(got).To(HaveLen(3))
		Expect(got[2].Counter).To(BeZero())
		Expect(got[2].Pointers).To(BeEmpty())
		again := xfs.NewMem()
		Expect(oldlayout.Write(again, got...)).To(Succeed())
		Expect(files(again)).To(Equal(files(mem)))
	})

	It("Should write a virtual channel as v0.62.0 does, with only meta.json", func() {
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, oldlayout.Key{Channel: virtualChannel})).
			To(Succeed())
		Expect(files(mem)).To(Equal(map[string][]byte{
			"8/meta.json": []byte(virtualMeta),
		}))
	})

	DescribeTable("Should write again each root that the old open path writes",
		func(ctx SpecContext, write func(context.Context, *cesium.DB)) {
			old := xfs.NewMem()
			db := open(ctx, old, cesium.WithFileSizeCap(48*telem.Byte))
			write(ctx, db)
			Expect(db.Close(ctx)).To(Succeed())
			roundTrip(old)
			again := open(ctx, old, cesium.WithFileSizeCap(48*telem.Byte))
			Expect(again.Close(ctx)).To(Succeed())
			roundTrip(old)
		},
		Entry("channels with no samples", func(ctx context.Context, db *cesium.DB) {
			createPair(ctx, db)
		}),
		Entry("writers that switch files", func(ctx context.Context, db *cesium.DB) {
			createPair(ctx, db)
			writeSeconds(ctx, db, 1, 2, 3, 4, 5, 6, 7, 8)
			writeSeconds(ctx, db, 20, 21, 22)
			writeSeconds(ctx, db, 30)
		}),
		Entry("a deleted time range", func(ctx context.Context, db *cesium.DB) {
			createPair(ctx, db)
			writeSeconds(ctx, db, 1, 2, 3, 4, 5, 6, 7, 8)
			writeSeconds(ctx, db, 20, 21, 22)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{2},
				nil,
				(3 * telem.SecondTS).Range(21*telem.SecondTS),
			)).To(Succeed())
		}),
		Entry("a deleted channel", func(ctx context.Context, db *cesium.DB) {
			createPair(ctx, db)
			writeSeconds(ctx, db, 1, 2, 3)
			Expect(db.Delete([]cesium.ChannelKey{2})).To(Succeed())
		}),
	)
})
