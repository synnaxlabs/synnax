// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"fmt"
	"math"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The access check of a dispatch in a batch", func() {
	// timeout makes a spec fail when a check waits for the lock that its own batch
	// holds.
	const timeout = SpecTimeout(30 * time.Second)
	// newUser creates a user that can do actions to every group.
	newUser := func(ctx SpecContext, actions ...access.Action) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			svc.RBAC,
			svc.User,
			user.User{Name: "user-" + uuid.New().String()},
		))
		if len(actions) > 0 {
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				u.Key,
				actions,
				resource.ID{Type: resource.TypeGroup},
			))
		}
		return u
	}
	// batchOf returns the body of a batch of requests.
	batchOf := func(requests ...string) string {
		return fmt.Sprintf(`{"requests": [%s]}`, strings.Join(requests, ", "))
	}
	// renameChannel returns the request that renames the channel with key.
	renameChannel := func(key channel.Key, name string) string {
		return fmt.Sprintf(`{"endpoint": "/channel/dispatch", "payload": {
			"key": %d, "actions": [{"type": "rename", "rename": {"name": %q}}]
		}}`, key, name)
	}
	// renameGroup returns the request that renames the group with key.
	renameGroup := func(key group.Key, name string) string {
		return fmt.Sprintf(`{"endpoint": "/group/dispatch", "payload": {
			"key": %q,
			"actions": [{"type": "set", "set": {"path": ["name"], "value": %q}}]
		}}`, key, name)
	}
	createChannel := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle: UniqueChannelName(), DataType: telem.Float32T, Virtual: true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}

	DescribeTable("Should deny a subject that cannot update the record",
		func(ctx SpecContext, target func(SpecContext) (string, resource.ID)) {
			u := newUser(ctx)
			request, id := target(ctx)
			Expect(execBatch(ctx, u, batchOf(request))).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("%s cannot update %s", u.ResourceID(), id)),
			))
		},
		Entry("a channel that does not exist", timeout,
			func(SpecContext) (string, resource.ID) {
				key := channel.Key(math.MaxUint32)
				return renameChannel(key, UniqueChannelName()), channel.ResourceID(key)
			}),
		Entry("a channel, with the name of another one", timeout,
			func(ctx SpecContext) (string, resource.ID) {
				key, other := createChannel(ctx).Key(), createChannel(ctx)
				return renameChannel(key, other.Handle), channel.ResourceID(key)
			}),
		Entry("a group that does not exist", timeout,
			func(SpecContext) (string, resource.ID) {
				key := uuid.New()
				return renameGroup(key, UniqueChannelName()), group.ResourceID(key)
			}),
		Entry("a group, with the name of another one", timeout,
			func(ctx SpecContext) (string, resource.ID) {
				key, other := createFolder(ctx).Key, createFolder(ctx)
				return renameGroup(key, other.Name), group.ResourceID(key)
			}),
	)

	It("Should let a subject that can only create groups rename a group that the "+
		"batch creates", timeout, func(ctx SpecContext) {
		u := newUser(ctx, access.ActionCreate)
		key, name := uuid.New(), "renamed-"+uuid.New().String()
		create := fmt.Sprintf(`{"endpoint": "/group/create", "payload": {"groups": [
			{"key": %q, "name": "first", "scope": "range"}
		]}}`, key)
		MustSucceed(execBatch(ctx, u, batchOf(create, renameGroup(key, name))))
		var g group.Group
		Expect(svc.Group.NewRetrieve().
			Where(group.MatchKeys(key)).
			Entry(&g).
			Exec(ctx, db)).To(Succeed())
		Expect(g.Name).To(Equal(name))
	})

	It(
		"Should rename a channel and a group in one batch",
		timeout,
		func(ctx SpecContext) {
			u := newUser(ctx, access.ActionUpdate)
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				svc.User,
				u.Key,
				[]access.Action{access.ActionUpdate},
				resource.ID{Type: resource.TypeChannel},
			))
			ch, g := createChannel(ctx), createFolder(ctx)
			chName, gName := UniqueChannelName(), UniqueChannelName()
			MustSucceed(execBatch(ctx, u, batchOf(
				renameChannel(ch.Key(), chName),
				renameGroup(g.Key, gName),
			)))
			Expect(svc.Channel.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			Expect(ch.Handle).To(Equal(chName))
			Expect(svc.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Entry(&g).
				Exec(ctx, db)).To(Succeed())
			Expect(g.Name).To(Equal(gName))
		},
	)
})
