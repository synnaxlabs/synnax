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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete and the ranges in its bounds", func() {
	// Each spec has 1,000 seconds of its own, since the ranges of the other specs
	// stay in the DB.
	var base int
	BeforeEach(func() {
		base = 1_000_000 + 1_000*CurrentSpecReport().LeafNodeLocation.LineNumber
	})
	between := func(start, end int) telem.TimeRange {
		return telem.NewRangeSeconds(base+start, base+end)
	}
	// written creates a channel with the samples 0 to 9 at the first ten seconds.
	written := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := createStored(ctx, telem.Int64T)
		writeStored(
			ctx, ch, between(0, 1).Start,
			telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9),
		)
		return ch
	}
	samples := func(ctx SpecContext, ch channel.Channel) []int64 {
		GinkgoHelper()
		iter := MustSucceed(framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		var res []int64
		for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
			for _, s := range iter.Value().Get(ch.Key()).Series {
				for i := range int(s.Len()) {
					res = append(res, s.ValueAt[int64](i))
				}
			}
		}
		return res
	}
	createRange := func(
		ctx SpecContext,
		name string,
		start, end int,
	) ranger.Range {
		GinkgoHelper()
		r := ranger.Range{Name: name, TimeRange: between(start, end)}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Ranger.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	// createSubject returns a user that can delete the samples of ch, and retrieve
	// each of visible.
	createSubject := func(
		ctx SpecContext,
		ch channel.Channel,
		visible ...resource.ID,
	) resource.ID {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc, user.User{Name: uuid.New().String()},
		))
		MustSucceed(rbactestutil.Grant(
			ctx, db, rbacSvc, userSvc, u.Key,
			[]access.Action{access.ActionDelete},
			svcframer.ResourceIDs(channel.Keys{ch.Key()})...,
		))
		if len(visible) > 0 {
			MustSucceed(rbactestutil.Grant(
				ctx, db, rbacSvc, userSvc, u.Key,
				[]access.Action{access.ActionRetrieve}, visible...,
			))
		}
		return u.ResourceID()
	}

	type kept struct{ start, end int }
	DescribeTable(
		"Should keep the samples in ranges, and preview the same cut",
		func(ctx SpecContext, ranges []kept, left []int64) {
			ch := written(ctx)
			for _, r := range ranges {
				createRange(ctx, "kept", r.start, r.end)
			}
			req := apiframer.DeleteRequest{
				Keys:   channel.Keys{ch.Key()},
				Bounds: between(2, 8),
			}
			all := apiframer.PreviewDeleteRequest{DeleteRequest: req}
			all.Bounds = between(0, 10)
			before := MustSucceed(apiSvc.PreviewDelete(rootCtx(ctx), all)).Size
			preview := MustSucceed(apiSvc.PreviewDelete(
				rootCtx(ctx),
				apiframer.PreviewDeleteRequest{DeleteRequest: req, KeepRanges: true},
			))
			Expect(preview.InRanges).To(BeZero())
			Expect(preview.Ranges).To(BeEmpty())
			Expect(preview.HiddenRanges).To(BeZero())
			MustSucceed(apiSvc.DeleteOutsideRanges(rootCtx(ctx), req))
			Expect(samples(ctx, ch)).To(Equal(left))
			after := MustSucceed(apiSvc.PreviewDelete(rootCtx(ctx), all)).Size
			Expect(preview.Size).To(BeNumerically("~", before-after, 60))
		},
		Entry("with none", nil, []int64{0, 1, 8, 9}),
		Entry("with one inside", []kept{{4, 6}}, []int64{0, 1, 4, 5, 8, 9}),
		Entry(
			"with two that touch",
			[]kept{{3, 4}, {4, 6}},
			[]int64{0, 1, 3, 4, 5, 8, 9},
		),
		Entry("with two that overlap", []kept{{3, 5}, {4, 6}},
			[]int64{0, 1, 3, 4, 5, 8, 9}),
		Entry("with one in another", []kept{{3, 7}, {4, 5}},
			[]int64{0, 1, 3, 4, 5, 6, 8, 9}),
		Entry("with one over each end", []kept{{0, 3}, {7, 20}},
			[]int64{0, 1, 2, 7, 8, 9}),
		Entry("with one over all of it", []kept{{0, 20}},
			[]int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}),
		Entry("with one that only touches it", []kept{{0, 2}, {8, 9}},
			[]int64{0, 1, 8, 9}),
	)

	It("Should delete the samples in ranges by default, and preview each loss once",
		func(ctx SpecContext) {
			ch := written(ctx)
			inner := createRange(ctx, "inner", 2, 4)
			outer := createRange(ctx, "outer", 1, 6)
			createRange(ctx, "outside", 8, 10)
			createRange(ctx, "empty", 100, 200)
			req := apiframer.DeleteRequest{
				Names:  []string{ch.Name},
				Bounds: between(0, 8),
			}
			preview := MustSucceed(apiSvc.PreviewDelete(
				rootCtx(ctx),
				apiframer.PreviewDeleteRequest{DeleteRequest: req},
			))
			Expect(preview.HiddenRanges).To(BeZero())
			Expect(preview.Ranges).To(HaveLen(2))
			Expect(preview.Ranges[0].Key).To(Equal(outer.Key))
			Expect(preview.Ranges[0].Name).To(Equal("outer"))
			Expect(preview.Ranges[0].Size).To(Equal(preview.InRanges))
			Expect(preview.Ranges[1].Key).To(Equal(inner.Key))
			Expect(preview.Ranges[1].Size).To(And(
				BeNumerically(">", 0), BeNumerically("<", preview.InRanges),
			))
			Expect(preview.Size).To(BeNumerically(">", preview.InRanges))
			MustSucceed(apiSvc.Delete(rootCtx(ctx), req))
			Expect(samples(ctx, ch)).To(Equal([]int64{8, 9}))
		})

	It("Should count the ranges that the caller cannot retrieve, and keep them too",
		func(ctx SpecContext) {
			ch := written(ctx)
			visible := createRange(ctx, "visible", 2, 4)
			createRange(ctx, "hidden", 6, 8)
			subject := subjectCtx(ctx, createSubject(ctx, ch, visible.ResourceID()))
			req := apiframer.DeleteRequest{
				Keys:   channel.Keys{ch.Key()},
				Bounds: between(0, 10),
			}
			preview := MustSucceed(apiSvc.PreviewDelete(
				subject,
				apiframer.PreviewDeleteRequest{DeleteRequest: req},
			))
			Expect(preview.Ranges).To(HaveLen(1))
			Expect(preview.Ranges[0].Key).To(Equal(visible.Key))
			Expect(preview.HiddenRanges).To(BeEquivalentTo(1))
			Expect(preview.InRanges).To(BeNumerically(">", preview.Ranges[0].Size))
			MustSucceed(apiSvc.DeleteOutsideRanges(subject, req))
			Expect(samples(ctx, ch)).To(Equal([]int64{2, 3, 6, 7}))
		})

	It("Should refuse a delete, and its preview, that the caller cannot do", func(
		ctx SpecContext,
	) {
		mine, other := written(ctx), written(ctx)
		subject := subjectCtx(ctx, createSubject(ctx, mine))
		req := apiframer.DeleteRequest{
			Keys:   channel.Keys{mine.Key(), other.Key()},
			Bounds: between(0, 10),
		}
		Expect(apiSvc.PreviewDelete(
			subject,
			apiframer.PreviewDeleteRequest{DeleteRequest: req},
		)).Error().To(MatchError(access.ErrDenied))
		Expect(apiSvc.DeleteOutsideRanges(subject, req)).Error().
			To(MatchError(access.ErrDenied))
		Expect(samples(ctx, mine)).To(HaveLen(10))
	})

	It("Should report what a client deletes as deleted", func(ctx SpecContext) {
		ch := written(ctx)
		createRange(ctx, "kept", 4, 6)
		var changes []svcframer.HistoryChange
		DeferCleanup(framerSvc.OnHistoryChange(
			func(_ context.Context, c svcframer.HistoryChange) {
				changes = append(changes, c)
			},
		))
		keys := channel.Keys{ch.Key()}
		MustSucceed(apiSvc.Delete(
			rootCtx(ctx),
			apiframer.DeleteRequest{Keys: keys, Bounds: between(0, 2)},
		))
		MustSucceed(apiSvc.DeleteOutsideRanges(
			rootCtx(ctx),
			apiframer.DeleteRequest{Keys: keys, Bounds: between(2, 6)},
		))
		Expect(changes).To(Equal([]svcframer.HistoryChange{
			{
				Key:       ch.Key(),
				TimeRange: between(0, 2),
				Kind:      svcframer.HistoryDeleted,
			},
			{
				Key:       ch.Key(),
				TimeRange: between(2, 4),
				Kind:      svcframer.HistoryDeleted,
			},
		}))
	})

	It("Should let records change while it deletes the times between ranges", func(
		ctx SpecContext,
	) {
		ch := written(ctx)
		createRange(ctx, "kept", 4, 6)
		var commits int
		disconnect := framerSvc.OnHistoryChange(func(
			hCtx context.Context,
			change svcframer.HistoryChange,
		) {
			if change.Key != ch.Key() {
				return
			}
			defer GinkgoRecover()
			commits++
			r := ranger.Range{Name: "during", TimeRange: between(500, 501)}
			Expect(db.WithTx(hCtx, func(tx gorp.Tx) error {
				return svc.Ranger.NewWriter(tx).Create(hCtx, &r)
			})).To(Succeed())
		})
		defer disconnect()
		MustSucceed(apiSvc.DeleteOutsideRanges(rootCtx(ctx), apiframer.DeleteRequest{
			Keys:   channel.Keys{ch.Key()},
			Bounds: between(0, 10),
		}))
		Expect(commits).To(Equal(2))
		Expect(samples(ctx, ch)).To(Equal([]int64{4, 5}))
	})
})
