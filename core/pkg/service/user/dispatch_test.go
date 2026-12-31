// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Dispatch", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) {
		u = createUser(ctx, uuid.New().String(), false)
	})
	dispatch := func(ctx context.Context, key user.Key, acts ...user.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, key, acts...)
		})
	}
	set := func(path string, value any) user.Action {
		return user.NewSetAction(user.SetPayload{Path: []string{path}, Value: value})
	}
	retrieve := func(ctx context.Context, key user.Key) user.User {
		GinkgoHelper()
		var res user.User
		Expect(svc.NewRetrieve().Where(user.MatchKeys(key)).Entry(&res).Exec(ctx, db)).
			To(Succeed())
		return res
	}

	It("Should store the edited name and role", func(ctx SpecContext) {
		Expect(dispatch(ctx, u.Key, set("name", "b"), set("role", owner))).To(Succeed())
		Expect(retrieve(ctx, u.Key)).
			To(Equal(user.User{Key: u.Key, Name: "b", Role: owner}))
	})

	DescribeTable("Should refuse an action and store nothing", func(
		ctx SpecContext,
		act func() user.Action,
		matcher OmegaMatcher,
	) {
		Expect(dispatch(ctx, u.Key, set("name", "b"), act())).To(matcher)
		Expect(retrieve(ctx, u.Key)).To(Equal(u))
	},
		Entry("a path outside the editable fields", func() user.Action {
			return set("root_user", true)
		}, MatchError(validate.ErrValidation)),
		Entry("an empty name", func() user.Action {
			return set("name", "")
		}, MatchError(ContainSubstring("name: required"))),
		Entry("a role that does not exist", func() user.Action {
			return set("role", uuid.New())
		}, MatchError(MatchRegexp(`role: role \S+ does not exist`))),
		Entry("a create", func() user.Action {
			return user.NewCreateAction(user.CreatePayload{User: u})
		}, MatchError(ContainSubstring("only the Core dispatches a user create"))),
	)

	It("Should refuse to change the role of a root user", func(ctx SpecContext) {
		r := createUser(ctx, uuid.New().String(), true)
		Expect(dispatch(ctx, r.Key, set("role", member))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot change the role of root user")),
		))
		Expect(retrieve(ctx, r.Key).Role).To(Equal(owner))
	})

	It("Should store the disabled flag", func(ctx SpecContext) {
		Expect(dispatch(ctx, u.Key, set("disabled", true))).To(Succeed())
		Expect(retrieve(ctx, u.Key).Disabled).To(BeTrue())
		Expect(dispatch(ctx, u.Key, set("disabled", false))).To(Succeed())
		Expect(retrieve(ctx, u.Key)).To(Equal(u))
	})

	It("Should refuse to disable a root user", func(ctx SpecContext) {
		r := createUser(ctx, uuid.New().String(), true)
		Expect(dispatch(ctx, r.Key, set("disabled", true))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot disable root user")),
		))
		Expect(retrieve(ctx, r.Key).Disabled).To(BeFalse())
	})

	It("Should let a root user change its name", func(ctx SpecContext) {
		r := createUser(ctx, uuid.New().String(), true)
		Expect(dispatch(ctx, r.Key, set("name", "renamed root"))).To(Succeed())
		Expect(retrieve(ctx, r.Key).Name).To(Equal("renamed root"))
	})

	It("Should return not found for a missing user", func(ctx SpecContext) {
		Expect(dispatch(ctx, uuid.New(), set("name", "b"))).
			To(MatchError(query.ErrNotFound))
	})
})
