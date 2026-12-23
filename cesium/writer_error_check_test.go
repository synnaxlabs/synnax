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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: the errors of a writer", func() {
	var (
		db       *cesium.DB
		indexKey cesium.ChannelKey
		dataKey  cesium.ChannelKey
		keys     []cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		indexKey, dataKey = 1, 2
		keys = []cesium.ChannelKey{indexKey, dataKey}
	})
	open := func(ctx context.Context) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    indexKey,
			Start:    10 * telem.SecondTS,
			Types: testutil.Types(
				testutil.Channel{
					Key:      indexKey,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				testutil.Channel{Key: dataKey, Index: indexKey, DataType: telem.Int64T},
			),
		}))
	}
	// breakWriter writes series of two lengths to w and returns the error that broke
	// it.
	breakWriter := func(ctx context.Context, w *cesium.Writer) error {
		GinkgoHelper()
		_, _, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1),
		}), nil)
		Expect(err).To(MatchError(validate.ErrValidation))
		return err
	}
	calls := []TableEntry{
		Entry("Write", func(ctx context.Context, w *cesium.Writer) error {
			_, _, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(12),
				telem.NewSeriesV[int64](3),
			}), nil)
			return err
		}),
		Entry("Commit", func(ctx context.Context, w *cesium.Writer) error {
			_, _, err := w.Commit(ctx, nil)
			return err
		}),
		Entry("Sync", func(ctx context.Context, w *cesium.Writer) error {
			return w.Sync(ctx)
		}),
		Entry("EndDomain", func(ctx context.Context, w *cesium.Writer) error {
			_, err := w.EndDomain(ctx, nil)
			return err
		}),
		Entry("BreakDomain", func(ctx context.Context, w *cesium.Writer) error {
			return w.BreakDomain(ctx, nil)
		}),
		Entry("Close", func(ctx context.Context, w *cesium.Writer) error {
			return w.Close(ctx)
		}),
	}
	DescribeTable("Should return the error that broke the writer",
		func(ctx SpecContext, call func(context.Context, *cesium.Writer) error) {
			w := open(ctx)
			err := breakWriter(ctx, w)
			Expect(call(ctx, w)).To(MatchError(err))
			Expect(w.Close(ctx)).To(MatchError(err))
		},
		calls,
	)
	DescribeTable("Should return the error that broke the writer after Close",
		func(ctx SpecContext, call func(context.Context, *cesium.Writer) error) {
			w := open(ctx)
			err := breakWriter(ctx, w)
			Expect(w.Close(ctx)).To(MatchError(err))
			Expect(call(ctx, w)).To(MatchError(err))
		},
		calls,
	)
})
