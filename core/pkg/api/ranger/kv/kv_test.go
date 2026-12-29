// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kv_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apikv "github.com/synnaxlabs/synnax/pkg/api/ranger/kv"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/kv"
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

func listPairs(ctx SpecContext, r ranger.Range) []kv.Pair {
	GinkgoHelper()
	return MustSucceed(svc.KV.NewReader(db).List(ctx, r.Key))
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
	createAs := func(ctx SpecContext, pairs ...kv.Pair) (apikv.CreateResponse, error) {
		return create(AuthedCtx(ctx, u), apikv.CreateRequest{Pairs: pairs})
	}
	It("Should refuse the create without update on the range", func(ctx SpecContext) {
		Expect(createAs(ctx, kv.Pair{Range: r.Key, Key: "k", Value: "v"})).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(listPairs(ctx, r)).To(BeEmpty())
	})
	It("Should create the pair with update on the range", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		pair := kv.Pair{Range: r.Key, Key: "k", Value: "v"}
		Expect(createAs(ctx, pair)).
			To(Equal(apikv.CreateResponse{Pairs: []kv.Pair{pair}}))
		Expect(listPairs(ctx, r)).To(Equal([]kv.Pair{pair}))
	})
	It("Should refuse a pair whose key exists", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		MustSucceed(createAs(ctx, kv.Pair{Range: r.Key, Key: "k", Value: "v"}))
		Expect(createAs(ctx, kv.Pair{Range: r.Key, Key: "k", Value: "other"})).
			Error().To(MatchError(validate.ErrValidation))
		Expect(listPairs(ctx, r)).
			To(Equal([]kv.Pair{{Range: r.Key, Key: "k", Value: "v"}}))
	})
})

var _ = Describe("Retrieve", func() {
	var (
		u    user.User
		r    ranger.Range
		pair kv.Pair
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
		pair = kv.Pair{Range: r.Key, Key: "k", Value: "v"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.KV.NewWriter(tx).Create(ctx, pair)
		})).To(Succeed())
	})
	It("Should refuse the retrieve without retrieve on the range", func(
		ctx SpecContext,
	) {
		Expect(retrieve(AuthedCtx(ctx, u), apikv.RetrieveRequest{Range: r.Key})).
			Error().To(Denied(u, access.ActionRetrieve, r.ResourceID()))
	})
	DescribeTable("Should return the pairs with retrieve on the range", func(
		ctx SpecContext,
		keys []string,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(
			AuthedCtx(ctx, u),
			apikv.RetrieveRequest{Range: r.Key, Keys: keys},
		)).To(Equal(apikv.RetrieveResponse{Pairs: []kv.Pair{pair}}))
	},
		Entry("for every key", nil),
		Entry("for the given keys", []string{"k"}),
	)
	It("Should return the pairs of several ranges in one call", func(ctx SpecContext) {
		other := createRange(ctx)
		second := kv.Pair{Range: other.Key, Key: "k", Value: "w"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.KV.NewWriter(tx).Create(ctx, second)
		})).To(Succeed())
		req := apikv.RetrieveRequest{Ranges: []ranger.Key{r.Key, other.Key}}
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req)).
			Error().To(Denied(u, access.ActionRetrieve, other.ResourceID()))
		grant(ctx, u, access.ActionRetrieve, other.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req)).
			To(Equal(apikv.RetrieveResponse{Pairs: []kv.Pair{pair, second}}))
	})
	DescribeTable("Should refuse a request", func(
		ctx SpecContext,
		req func() apikv.RetrieveRequest,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(AuthedCtx(ctx, u), req())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[ranges]: must have either range or ranges")),
		))
	},
		Entry("with both a range and ranges", func() apikv.RetrieveRequest {
			return apikv.RetrieveRequest{Range: r.Key, Ranges: []ranger.Key{r.Key}}
		}),
		Entry("with none", func() apikv.RetrieveRequest {
			return apikv.RetrieveRequest{}
		}),
	)
	It("Should return a not-found error for a key with no pair", func(
		ctx SpecContext,
	) {
		grant(ctx, u, access.ActionRetrieve, r.ResourceID())
		Expect(retrieve(
			AuthedCtx(ctx, u),
			apikv.RetrieveRequest{Range: r.Key, Keys: []string{"missing"}},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Dispatch", func() {
	var (
		u    user.User
		r    ranger.Range
		pair kv.Pair
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		r = createRange(ctx)
		pair = kv.Pair{Range: r.Key, Key: "k", Value: "stored"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.KV.NewWriter(tx).Create(ctx, pair)
		})).To(Succeed())
	})
	dispatchAs := func(ctx SpecContext, value string) (apikv.DispatchResponse, error) {
		return dispatch(AuthedCtx(ctx, u), apikv.DispatchRequest{
			Key: pair.GorpKey(),
			Actions: []kv.Action{kv.NewSetAction(
				kv.SetPayload{Path: []string{"value"}, Value: value},
			)},
		})
	}
	It("Should change the value with update on the range", func(ctx SpecContext) {
		grant(ctx, u, access.ActionUpdate, r.ResourceID())
		Expect(MustSucceed(dispatchAs(ctx, "changed")).Actions).To(BeEmpty())
		Expect(listPairs(ctx, r)).
			To(Equal([]kv.Pair{{Range: r.Key, Key: "k", Value: "changed"}}))
	})
	It("Should refuse a change without update on the range", func(ctx SpecContext) {
		Expect(dispatchAs(ctx, "changed")).Error().
			To(Denied(u, access.ActionUpdate, r.ResourceID()))
		Expect(listPairs(ctx, r)).To(Equal([]kv.Pair{pair}))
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
			return svc.KV.NewWriter(tx).Create(ctx, []kv.Pair{
				{Range: r.Key, Key: "k", Value: "v"},
			}...)
		})).To(Succeed())
	})
	deleteAs := func(ctx SpecContext, keys ...string) (struct{}, error) {
		return del(AuthedCtx(ctx, u), apikv.DeleteRequest{Range: r.Key, Keys: keys})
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
