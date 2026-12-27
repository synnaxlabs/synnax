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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
		ch := testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
		Eventually(func() error {
			return write(
				ctx,
				db,
				telem.SecondTS,
				telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(1)),
				ch,
			)
		}).Should(Succeed())
	})

	It("Should let a channel take the key of a virtual channel directory, which "+
		"loads as torn", func(ctx SpecContext) {
		db := openDBOnFS(ctx, mem)
		stop := StartRun(db.Run)
		ch := testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
		Expect(write(
			ctx,
			db,
			telem.SecondTS,
			telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(1)),
			ch,
		)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = mustOpenDBOnFS(ctx, mem)
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series).
			To(ConsistOf(HaveField("Data", telem.NewSeriesSecondsTSV(1).Data)))
	})
})
