// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dispatch", func() {
	setName := func(name string) group.Action {
		return group.NewSetAction(group.SetPayload{Path: []string{"name"}, Value: name})
	}
	setHandle := func(h string) group.Action {
		return group.NewSetAction(group.SetPayload{Path: []string{"handle"}, Value: h})
	}
	setParent := func(parent group.Group) group.Action {
		return group.NewSetParentAction(group.SetParentPayload{
			Parent: new(parent.ResourceID()),
		})
	}
	record := func() *Recorder[group.Key, group.Action] {
		rec := &Recorder[group.Key, group.Action]{}
		DeferCleanup(svc.Group.Actions().OnChange(rec.Record))
		return rec
	}

	DescribeTable(
		"Should apply the actions to a folder with the dispatch key on the broadcast",
		func(ctx SpecContext, scope resource.Type, followed ...any) {
			parent := newGroup(ctx, scope, nil)
			g := newGroup(ctx, scope, nil)
			u := newUser(ctx, grant(update, g.ResourceID(), parent.ResourceID()))
			name := "renamed-" + uuid.New().String()
			acts := []group.Action{setName(name), setParent(parent)}
			rec := record()
			Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key:         g.Key,
				DispatchKey: "dk",
				Actions:     acts,
			})).To(Equal(apigroup.DispatchResponse{Actions: []group.Action{}}))
			stored := retrieve(ctx, g.Key)
			Expect(stored.Name).To(Equal(name))
			Expect(stored.Parent).To(Equal(new(parent.ResourceID())))
			Expect(rec.Snapshot()).To(HaveExactElements(append([]any{SatisfyAll(
				HaveField("Key", g.Key),
				HaveField("DispatchKey", "dk"),
				HaveField("Actions", acts),
			)}, followed...)...))
		},
		Entry("a channel folder, through the channel tree", resource.TypeChannel,
			SatisfyAll(
				HaveField("DispatchKey", ""),
				HaveField("Actions", ConsistOf(
					HaveField("Set.Path", []string{"handle"}),
				)),
			)),
		Entry("a folder of another scope", resource.TypeRange),
	)

	// createNamed creates a channel folder that holds a channel, and an Arc whose text
	// names the channel through the folder. fn returns that text for a folder handle.
	createNamed := func(ctx SpecContext) (group.Group, arc.Arc, func(string) string) {
		GinkgoHelper()
		g := group.Group{
			Name:   "Pressures",
			Handle: UniqueChannelName(),
			Scope:  resource.TypeChannel,
		}
		ch := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float32T}
		ch.Virtual = true
		fn := func(dir string) string {
			return "func a() f64 {\n    return " + dir + "." + ch.Handle + "\n}"
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{
				Variant: arc.TextSource{Text: text.Text{Raw: fn(g.Handle)}},
			},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Group.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			ch.Group = &g.Key
			if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			return svc.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return g, a, fn
	}

	It("Should edit the Arc text that names a path below a channel folder whose "+
		"handle it changes", func(ctx SpecContext) {
		g, a, fn := createNamed(ctx)
		u := newUser(ctx, grant(update, g.ResourceID(), a.ResourceID()))
		next := UniqueChannelName()
		MustSucceed(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
			Key:     g.Key,
			Actions: []group.Action{setHandle(next)},
		}))
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
		Expect(ok).To(BeTrue())
		Expect(src.Source).To(Equal(fn(next)))
	})

	DescribeTable(
		"Should refuse a new handle whose text edit the subject cannot make, and "+
			"name the Arc only to a subject that can retrieve it",
		func(ctx SpecContext, retrievable bool) {
			g, a, fn := createNamed(ctx)
			policies := []policy.Policy{grant(update, g.ResourceID())}
			if retrievable {
				policies = append(policies, grant(
					[]access.Action{access.ActionRetrieve},
					a.ResourceID(),
				))
			}
			u := newUser(ctx, policies...)
			match := Denied(u, access.ActionUpdate, a.ResourceID())
			if !retrievable {
				match = SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot update a record that it cannot retrieve",
						u.ResourceID(),
					)),
					Not(MatchError(ContainSubstring(a.ResourceID().String()))),
				)
			}
			Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key:     g.Key,
				Actions: []group.Action{setHandle(UniqueChannelName())},
			})).Error().To(match)
			src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src.Source).To(Equal(fn(g.Handle)))
		},
		Entry("a subject that cannot retrieve the Arc", false),
		Entry("a subject that can retrieve the Arc", true),
	)

	It("Should refuse a group that does not exist", func(ctx SpecContext) {
		u := newUser(ctx, grant(update, groups))
		Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
			Key:     uuid.New(),
			Actions: []group.Action{setName("missing")},
		})).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable(
		"Should refuse a folder that the subject cannot update as it refuses a key "+
			"that names no folder, before it prepares the text",
		func(ctx SpecContext, acts func() []group.Action) {
			g := newGroup(ctx, resource.TypeChannel, nil)
			u := newUser(ctx)
			missing := uuid.New()
			Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key:     g.Key,
				Actions: acts(),
			})).Error().To(Denied(u, access.ActionUpdate, g.ResourceID()))
			Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
				Key:     missing,
				Actions: acts(),
			})).Error().To(Denied(u, access.ActionUpdate, group.ResourceID(missing)))
			stored := retrieve(ctx, g.Key)
			Expect(stored.Name).To(Equal(g.Name))
			Expect(stored.Parent).To(BeNil())
		},
		Entry("a rename", func() []group.Action {
			return []group.Action{setName(UniqueChannelName())}
		}),
		Entry("a move under a folder that does not exist", func() []group.Action {
			return []group.Action{setParent(group.Group{Key: uuid.New()})}
		}),
	)

	Describe("in an open transaction", func() {
		// timeout makes a spec fail when the dispatch waits for the lock that its own
		// transaction holds.
		const timeout = SpecTimeout(30 * time.Second)
		// dispatchIn renames the group with key as u in tx, as a batch does.
		dispatchIn := func(
			ctx SpecContext,
			tx gorp.Tx,
			u user.User,
			key group.Key,
			name string,
		) error {
			_, err := apiSvc.Dispatch(AuthedCtx(ctx, u), tx, apigroup.DispatchRequest{
				Key:     key,
				Actions: []group.Action{setName(name)},
			})
			return err
		}

		It("Should rename a group", timeout, func(ctx SpecContext) {
			g := newGroup(ctx, resource.TypeRange, nil)
			u := newUser(ctx, grant(update, g.ResourceID()))
			name := "renamed-" + uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return dispatchIn(ctx, tx, u, g.Key, name)
			})).To(Succeed())
			Expect(retrieve(ctx, g.Key).Name).To(Equal(name))
		})

		It("Should check access before it reads the group", timeout, func(
			ctx SpecContext,
		) {
			u, missing := newUser(ctx), uuid.New()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return dispatchIn(ctx, tx, u, missing, "missing")
			})).To(Denied(u, access.ActionUpdate, group.ResourceID(missing)))
		})

		It("Should leave the check of a group that the transaction creates to the "+
			"end of the transaction", timeout, func(ctx SpecContext) {
			u := newUser(ctx)
			g := group.Group{Name: "first", Scope: resource.TypeRange}
			name := "renamed-" + uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Group.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				return dispatchIn(ctx, tx, u, g.Key, name)
			})).To(Succeed())
			Expect(retrieve(ctx, g.Key).Name).To(Equal(name))
		})
	})
})
