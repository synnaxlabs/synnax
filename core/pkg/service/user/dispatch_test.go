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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

func set(path string, value any) user.Action {
	return user.NewSetAction(user.SetPayload{Path: []string{path}, Value: value})
}

// refusal is an action that the writer refuses, and the error it returns.
type refusal struct {
	name    string
	action  user.Action
	matcher OmegaMatcher
}

func refusals() []refusal {
	return []refusal{
		{
			"a path outside the editable fields",
			set("root_user", true),
			MatchError(validate.ErrValidation),
		},
		{
			"an empty name",
			set("name", ""),
			MatchError(ContainSubstring("name: required")),
		},
		{
			"a role that does not exist",
			set("role", uuid.New()),
			MatchError(MatchRegexp(`role: role \S+ does not exist`)),
		},
		{
			"a create",
			user.NewCreateAction(user.CreatePayload{}),
			MatchError(ContainSubstring("only the Core dispatches a user create")),
		},
	}
}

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

	DescribeTable(
		"Should refuse an action and store nothing",
		func(ctx SpecContext, r refusal) {
			Expect(dispatch(ctx, u.Key, set("name", "b"), r.action)).To(r.matcher)
			Expect(retrieve(ctx, u.Key)).To(Equal(u))
		},
		lo.Map(refusals(), func(r refusal, _ int) TableEntry {
			return Entry(r.name, r)
		}),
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
