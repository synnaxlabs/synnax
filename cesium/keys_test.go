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
	jsonv2 "encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/encoding/json"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Keys", func() {
	It("Should list each channel with its size, each deleted channel whose files "+
		"stay, and each virtual channel directory, in key order", func(ctx SpecContext) {
		mem := xfs.NewMem()
		virtual := GenerateChannelKey()
		Expect(meta.Write(
			MustSucceed(mem.Sub(channelKeyToPath(virtual))),
			cesium.Channel{Key: virtual, Virtual: true, DataType: telem.StringT},
			json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true)),
		)).To(Succeed())
		db := mustOpenDBOnFS(ctx, mem)
		index, data, deleted := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: index, DataType: telem.Float64T},
			cesium.Channel{Key: deleted, IsIndex: true, DataType: telem.TimestampT},
		)).To(Succeed())
		writeSamples(ctx, db, 1, index, data)
		// An open writer of the deleted key holds the removal of its files, which
		// otherwise can end before Keys runs.
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    10 * telem.SecondTS,
			Channels: []cesium.ChannelKey{deleted},
			Clock:    deleted,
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

	It("Should return ErrDBClosed once the DB is closed", func(ctx SpecContext) {
		db := openDBOnFS(ctx, xfs.NewMem())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Keys()).Error().To(MatchError(cesium.ErrDBClosed))
	})
})
