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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer open against stored types", func() {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
	})
	// config returns the config of a writer of idx and data from start, with idx typed
	// as clockType and data typed as dataType.
	config := func(
		start telem.TimeStamp,
		clockType, dataType telem.DataType,
	) cesium.WriterConfig {
		return cesium.WriterConfig{
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: clockType},
				testutil.Channel{Key: data, Index: idx, DataType: dataType},
			),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    start,
		}
	}
	// store commits two samples of values to data, typed as the type of values.
	store := func(ctx context.Context, values telem.Series) {
		GinkgoHelper()
		w := MustSucceed(
			db.OpenWriter(
				ctx,
				config(10*telem.SecondTS, telem.TimestampT, values.DataType),
			),
		)
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), values},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}

	It("Should refuse a writer that types a channel other than the type of its "+
		"stored samples", func(ctx SpecContext) {
		store(ctx, telem.NewSeriesV[int32](1, 2))
		Expect(db.OpenWriter(
			ctx,
			config(20*telem.SecondTS, telem.TimestampT, telem.Float64T),
		)).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"stores samples of another data type than float64",
			)),
		))
	})

	It("Should open a writer that types as timestamp a channel that stores int64 "+
		"samples", func(ctx SpecContext) {
		store(ctx, telem.NewSeriesV[int64](1, 2))
		w := MustSucceed(db.OpenWriter(
			ctx,
			config(20*telem.SecondTS, telem.TimestampT, telem.TimestampT),
		))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should refuse a writer whose clock is not typed as timestamp", func(
		ctx SpecContext,
	) {
		Expect(db.OpenWriter(
			ctx,
			config(10*telem.SecondTS, telem.Int64T, telem.Int64T),
		)).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("index channel must be of type timestamp")),
		))
	})
})
