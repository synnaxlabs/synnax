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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Virtual channel directories", func() {
	var (
		mem *xfs.MemFS
		key cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { mem = nil })
	})
	metaPath := func() string { return channelKeyToPath(key) + "/" + meta.File }
	BeforeEach(func() {
		mem = xfs.NewMem()
		key = GenerateChannelKey()
		// The old layout of v0.62 wrote a directory with a metadata file for each
		// leased virtual channel.
		Expect(oldlayout.Write(mem, oldlayout.Key{Channel: oldlayout.Channel{
			Key:      key,
			Virtual:  true,
			DataType: telem.StringT,
			Version:  3,
		}})).To(Succeed())
	})

	It("Should leave the metadata of a virtual channel as it was, so an undo reads it",
		func(ctx SpecContext) {
			before := MustSucceed(xfs.ReadFile(mem, metaPath()))
			db := openDBOnFS(ctx, mem)
			Expect(db.RetrieveChannel(ctx, key)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(xfs.ReadFile(mem, metaPath())).To(Equal(before))
		},
	)

	It("Should remove a virtual channel directory and free its key on a delete", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, mem)
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(mem.Exists).WithArguments(channelKeyToPath(key)).Should(BeFalse())
		// The delete finishes once its intent clears, after the directory goes.
		Eventually(func() error {
			return db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
		}).Should(Succeed())
	})

	It("Should let a channel take the key of a virtual channel directory, which "+
		"loads as torn", func(ctx SpecContext) {
		db := openDBOnFS(ctx, mem)
		stop := StartRun(db.Run)
		ch := cesium.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
		Expect(db.CreateChannel(ctx, ch)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, mem)
		Expect(db.RetrieveChannel(ctx, key)).To(SatisfyAll(
			HaveField("Key", key),
			HaveField("IsIndex", true),
			HaveField("DataType", telem.TimestampT),
		))
	})

	It("Should refuse to create a virtual channel", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      GenerateChannelKey(),
			Virtual:  true,
			DataType: telem.Int64T,
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot create a virtual channel, which has no storage",
			)),
		))
	})
})
