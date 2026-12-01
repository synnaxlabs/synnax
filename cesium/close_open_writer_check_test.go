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
	"github.com/synnaxlabs/cesium/internal/resource"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a DB.Close that an open writer refuses", func() {
	It("Should let a writer of data whose index another writer committed close, "+
		"and keep its samples", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := openDBOnFS(ctx, fs)
		stop := GoRun(ctx, db.Run)
		const index, data cesium.ChannelKey = 1, 2
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      index,
				Name:     "index",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Name:     "data",
				Index:    index,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		stamps := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			ControlSubject: testSubject,
			Channels:       []cesium.ChannelKey{index},
			Start:          10 * telem.SecondTS,
		}))
		MustSucceed(stamps.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{index},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11)},
		)))
		MustSucceed(stamps.Commit(ctx))
		Expect(stamps.Close()).To(Succeed())
		values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			ControlSubject: testSubject,
			Channels:       []cesium.ChannelKey{data},
			Start:          10 * telem.SecondTS,
		}))
		MustSucceed(values.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{data},
			[]telem.Series{telem.NewSeriesV[int64](1, 2)},
		)))
		MustSucceed(values.Commit(ctx))
		// A DB closes after Run returns.
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(MatchError(resource.ErrOpen))
		// The Close of the writer persists the index of its data.
		Expect(values.Close()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		db = mustOpenDBOnFS(ctx, fs)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
		Expect(fr.Get(index).Len()).To(Equal(int64(2)))
		Expect(fr.Get(data).Len()).To(Equal(int64(2)))
	})
})
