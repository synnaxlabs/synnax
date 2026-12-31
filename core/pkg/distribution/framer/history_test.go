// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OnHistoryChange", func() {
	It("Should report changes until the handler disconnects", func(ctx SpecContext) {
		dist := testutil.NewNode(ctx)
		chs := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "Hopper",
			DataType: telem.Int64T,
		}}))
		key := chs[0].Key()
		write := func(stamps ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{key},
				Start:          stamps[0] * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[key], key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(stamps...),
					telem.NewSeries(make([]int64, len(stamps))),
				},
			))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
		}
		var changes []framer.HistoryChange
		disconnect := dist.Framer.OnHistoryChange(
			func(_ context.Context, c framer.HistoryChange) {
				changes = append(changes, c)
			},
		)
		write(20, 21)
		write(10, 11)
		deleted := (20 * telem.SecondTS).Range(21 * telem.SecondTS)
		Expect(dist.Framer.DeleteTimeRange(ctx, channel.Keys{key}, deleted)).
			To(Succeed())
		disconnect()
		write(5, 6)
		Expect(changes).To(Equal([]framer.HistoryChange{
			{
				Key:       key,
				TimeRange: (10 * telem.SecondTS).Range(11*telem.SecondTS + 1),
				Kind:      framer.HistoryAdded,
			},
			{Key: key, TimeRange: deleted, Kind: framer.HistoryDeleted},
		}))
	})

	It("Should report the newest samples of a channel once a late commit stores them",
		func(ctx SpecContext) {
			dist := testutil.NewNode(ctx)
			key := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
				Name:     "Hopper",
				DataType: telem.Int64T,
			}}))[0].Key()
			var changes []framer.HistoryChange
			DeferCleanup(dist.Framer.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					changes = append(changes, c)
				},
			))
			w := DeferClose(MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:             channel.Keys{key},
				Start:            10 * telem.SecondTS,
				ControlSubject:   testSubject,
				EnableAutoCommit: new(false),
			})))
			clock := w.Clocks()[key]
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(BeTrue())
			Expect(changes).To(BeEmpty())
			MustCommit(w)
			tr := (10 * telem.SecondTS).Range(11*telem.SecondTS + 1)
			Expect(changes).To(ConsistOf(
				framer.HistoryChange{
					Key: key, TimeRange: tr, Kind: framer.HistoryCommitted,
				},
				framer.HistoryChange{
					Key: clock, TimeRange: tr, Kind: framer.HistoryCommitted,
				},
			))
		},
	)
})
