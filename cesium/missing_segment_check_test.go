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
	"os"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a channel whose segment file is missing", func() {
	DescribeTable("Should refuse a read of the channel as corrupt, read its index on, "+
		"and free the key for a new channel at a Delete", func(
		ctx SpecContext,
		reopen bool,
	) {
		fs := xfs.NewMem()
		db, closeDB := breakOpen(ctx, fs)
		types := testutil.Types(
			testutil.Channel{Key: breakIdx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: breakData, Index: breakIdx, DataType: telem.Int64T},
		)
		breakWrite(ctx, db, 10, 11, 12)
		segs := breakSegments(fs)
		Expect(segs).To(HaveLen(1))
		Expect(fs.Remove(segs[0])).To(Succeed())
		if reopen {
			closeDB()
			db, closeDB = breakOpen(ctx, fs)
		}
		DeferCleanup(func() { closeDB() })
		Expect(breakRead(ctx, db)).Error().To(SatisfyAll(
			beMarked(place.ErrCorrupt),
			MatchError(os.ErrNotExist),
			MatchError(ContainSubstring("segment file "+segs[0]+" is missing")),
		))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, breakIdx))
		Expect(fr.Get(breakIdx).Len()).To(BeEquivalentTo(3))
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Eventually(fs.Exists).WithArguments(path.Dir(segs[0])).Should(BeFalse())
		Eventually(func() error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{breakIdx, breakData},
				Clock:    breakIdx,
				Start:    13 * telem.SecondTS,
				Types:    types,
			})
			if err != nil {
				return err
			}
			return w.Close(ctx)
		}).Should(Succeed())
		Expect(breakValues(ctx, db)).To(BeEmpty())
	},
		Entry("while the database stays open", false),
		Entry("after a reopen", true),
	)
})
