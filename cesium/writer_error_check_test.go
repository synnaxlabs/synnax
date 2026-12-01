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
	"github.com/synnaxlabs/x/control"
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
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		indexKey, dataKey = 1, 2
		keys = []cesium.ChannelKey{indexKey, dataKey}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      indexKey,
				Name:     "index",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      dataKey,
				Name:     "data",
				Index:    indexKey,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
	})
	open := func(ctx context.Context) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:       keys,
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
	}
	// breakWriter writes series of two lengths to w and returns the error that broke
	// it.
	breakWriter := func(ctx context.Context, w *cesium.Writer) error {
		GinkgoHelper()
		_, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1),
		}))
		Expect(err).To(MatchError(validate.ErrValidation))
		return err
	}
	calls := []TableEntry{
		Entry("Write", func(ctx context.Context, w *cesium.Writer) error {
			_, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(12),
				telem.NewSeriesV[int64](3),
			}))
			return err
		}),
		Entry("Commit", func(ctx context.Context, w *cesium.Writer) error {
			_, err := w.Commit(ctx)
			return err
		}),
		Entry("Sync", func(_ context.Context, w *cesium.Writer) error {
			return w.Sync()
		}),
		Entry("SetAuthority", func(_ context.Context, w *cesium.Writer) error {
			return w.SetAuthority(cesium.WriterConfig{
				Authorities:    []control.Authority{control.AuthorityAbsolute - 1},
				ControlSubject: testSubject,
			})
		}),
		Entry("EndDomain", func(ctx context.Context, w *cesium.Writer) error {
			return w.EndDomain(ctx, indexKey)
		}),
		Entry("Close", func(_ context.Context, w *cesium.Writer) error {
			return w.Close()
		}),
	}
	DescribeTable("Should return the error that broke the writer",
		func(ctx SpecContext, call func(context.Context, *cesium.Writer) error) {
			w := open(ctx)
			err := breakWriter(ctx, w)
			Expect(call(ctx, w)).To(MatchError(err))
			Expect(w.Close()).To(MatchError(err))
		},
		calls,
	)
	DescribeTable("Should return the error that broke the writer after Close",
		func(ctx SpecContext, call func(context.Context, *cesium.Writer) error) {
			w := open(ctx)
			err := breakWriter(ctx, w)
			Expect(w.Close()).To(MatchError(err))
			Expect(call(ctx, w)).To(MatchError(err))
		},
		calls,
	)
	It("Should commit the index groups that DB.Write controls when another writer "+
		"controls a channel of a later group", func(ctx SpecContext) {
		laterIndex, other := cesium.ChannelKey(3), cesium.ChannelKey(4)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      laterIndex,
				Name:     "later index",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      other,
				Name:     "other",
				Index:    laterIndex,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:       []cesium.ChannelKey{other},
			Start:          10 * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		Expect(db.Write(
			ctx,
			10*telem.SecondTS,
			telem.MultiFrame(
				[]cesium.ChannelKey{indexKey, dataKey, laterIndex, other},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](3, 4),
				},
			),
		)).To(SatisfyAll(
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring("another writer controls the frame")),
		))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, indexKey, dataKey, other))
		Expect(fr.Get(indexKey).Len()).To(Equal(int64(2)))
		Expect(fr.Get(dataKey).Len()).To(Equal(int64(2)))
		Expect(fr.Get(other).Len()).To(BeZero())
		Expect(holder.Close()).To(Succeed())
	})
})
