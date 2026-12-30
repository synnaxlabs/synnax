// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apimetadata "github.com/synnaxlabs/synnax/pkg/api/ranger/metadata"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func createRange(ctx SpecContext) ranger.Range {
	GinkgoHelper()
	r := ranger.Range{Name: "Hot fire", TimeRange: telem.NewRangeSeconds(1, 5)}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Ranger.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

func listPairs(ctx SpecContext, r ranger.Range) []metadata.Pair {
	GinkgoHelper()
	return MustSucceed(svc.RangeMetadata.NewReader(db).List(ctx, r.Key))
}

var _ = Describe("Create", func() {
	var (
		u user.User
		r ranger.Range
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
	})
	createAs := func(ctx SpecContext, pairs ...metadata.Pair) (apimetadata.CreateResponse, error) {
		return create(AuthedCtx(ctx, u), apimetadata.CreateRequest{Pairs: pairs})
	}
	It("Should refuse the create without update on the range", func(ctx SpecContext) {
		Expect(
			createAs(ctx, metadata.Pair{Range: r.Key, Key: "k", Value: "v"}),
		).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(listPairs(ctx, r)).To(BeEmpty())
	})
	It("Should create the pair with update on the range", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		pair := metadata.Pair{Range: r.Key, Key: "k", Value: "v"}
		Expect(createAs(ctx, pair)).
			To(Equal(apimetadata.CreateResponse{Pairs: []metadata.Pair{pair}}))
		Expect(listPairs(ctx, r)).To(Equal([]metadata.Pair{pair}))
	})
	It("Should refuse a pair whose key exists", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		MustSucceed(createAs(ctx, metadata.Pair{Range: r.Key, Key: "k", Value: "v"}))
		Expect(createAs(ctx, metadata.Pair{Range: r.Key, Key: "k", Value: "other"})).
			Error().To(MatchError(validate.ErrValidation))
		Expect(listPairs(ctx, r)).
			To(Equal([]metadata.Pair{{Range: r.Key, Key: "k", Value: "v"}}))
	})
})

var _ = Describe("Retrieve", func() {
	var (
		u    user.User
		r    ranger.Range
		pair metadata.Pair
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
		pair = metadata.Pair{Range: r.Key, Key: "k", Value: "v"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RangeMetadata.NewWriter(tx).Create(ctx, pair)
		})).To(Succeed())
	})
	It("Should refuse the retrieve without retrieve on the range", func(
		ctx SpecContext,
	) {
		Expect(retrieve(AuthedCtx(ctx, u), apimetadata.RetrieveRequest{Range: r.Key})).
			Error().To(Denied(u, access.ActionRetrieve, r.ResourceID()))
	})
	DescribeTable("Should return the pairs with retrieve on the range", func(
		ctx SpecContext,
		keys []string,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(
			AuthedCtx(ctx, u),
			apimetadata.RetrieveRequest{Range: r.Key, Keys: keys},
		)).To(Equal(apimetadata.RetrieveResponse{Pairs: []metadata.Pair{pair}}))
	},
		Entry("for every key", nil),
		Entry("for the given keys", []string{"k"}),
	)
	It("Should return the pairs of several ranges in one call", func(ctx SpecContext) {
		other := createRange(ctx)
		second := metadata.Pair{Range: other.Key, Key: "k", Value: "w"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RangeMetadata.NewWriter(tx).Create(ctx, second)
		})).To(Succeed())
		req := apimetadata.RetrieveRequest{Ranges: []ranger.Key{r.Key, other.Key}}
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req)).
			Error().To(Denied(u, access.ActionRetrieve, other.ResourceID()))
		grant(ctx, u, access.ActionRetrieve, other.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req)).
			To(Equal(apimetadata.RetrieveResponse{Pairs: []metadata.Pair{pair, second}}))
	})
	DescribeTable("Should refuse a request", func(
		ctx SpecContext,
		req func() apimetadata.RetrieveRequest,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("ranges: must have either range or ranges")),
		))
	},
		Entry("with both a range and ranges", func() apimetadata.RetrieveRequest {
			return apimetadata.RetrieveRequest{
				Range:  r.Key,
				Ranges: []ranger.Key{r.Key},
			}
		}),
		Entry("with none", func() apimetadata.RetrieveRequest {
			return apimetadata.RetrieveRequest{}
		}),
	)
	It("Should return a not-found error for a key with no pair", func(
		ctx SpecContext,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(
			AuthedCtx(ctx, u),
			apimetadata.RetrieveRequest{Range: r.Key, Keys: []string{"missing"}},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Dispatch", func() {
	var (
		u    user.User
		r    ranger.Range
		pair metadata.Pair
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
		pair = metadata.Pair{Range: r.Key, Key: "k", Value: "stored"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RangeMetadata.NewWriter(tx).Create(ctx, pair)
		})).To(Succeed())
	})
	dispatchAs := func(ctx SpecContext, value string) (apimetadata.DispatchResponse, error) {
		return dispatch(AuthedCtx(ctx, u), apimetadata.DispatchRequest{
			Key: pair.GorpKey(),
			Actions: []metadata.Action{metadata.NewSetAction(
				metadata.SetPayload{Path: []string{"value"}, Value: value},
			)},
		})
	}
	It("Should change the value with update on the range", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		Expect(MustSucceed(dispatchAs(ctx, "changed")).Actions).To(BeEmpty())
		Expect(listPairs(ctx, r)).
			To(Equal([]metadata.Pair{{Range: r.Key, Key: "k", Value: "changed"}}))
	})
	It("Should refuse a change without update on the range", func(ctx SpecContext) {
		Expect(dispatchAs(ctx, "changed")).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(listPairs(ctx, r)).To(Equal([]metadata.Pair{pair}))
	})
})

var _ = Describe("Delete", func() {
	var (
		u user.User
		r ranger.Range
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RangeMetadata.NewWriter(tx).Create(ctx, []metadata.Pair{
				{Range: r.Key, Key: "k", Value: "v"},
			}...)
		})).To(Succeed())
	})
	deleteAs := func(ctx SpecContext, keys ...string) (struct{}, error) {
		return del(
			AuthedCtx(ctx, u),
			apimetadata.DeleteRequest{Range: r.Key, Keys: keys},
		)
	}
	It("Should refuse the delete without update on the range", func(ctx SpecContext) {
		Expect(deleteAs(ctx, "k")).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(listPairs(ctx, r)).To(HaveLen(1))
	})
	It("Should delete the pair with update on the range", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		MustSucceed(deleteAs(ctx, "k"))
		Expect(listPairs(ctx, r)).To(BeEmpty())
	})
	It("Should need no access to delete a key that matches no pair", func(
		ctx SpecContext,
	) {
		MustSucceed(deleteAs(ctx, "missing"))
		Expect(listPairs(ctx, r)).To(HaveLen(1))
	})
})
