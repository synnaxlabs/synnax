// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dispatch", func() {
	setName := func(name string) group.Action {
		return group.NewSetAction(group.SetPayload{Path: []string{"name"}, Value: name})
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
		func(ctx SpecContext, scope resource.Type) {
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
			Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
				HaveField("Key", g.Key),
				HaveField("DispatchKey", "dk"),
				HaveField("Actions", acts),
			)))
		},
		Entry("a channel folder, through the channel tree", resource.TypeChannel),
		Entry("a folder of another scope", resource.TypeRange),
	)

	// createNamed creates a channel folder that holds a channel, and an Arc whose text
	// names the channel through the folder. fn returns that text for a folder name.
	createNamed := func(ctx SpecContext) (group.Group, arc.Arc, func(string) string) {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		ch.Virtual = true
		fn := func(dir string) string {
			return "func a() f64 {\n    return " + dir + "." + ch.Name + "\n}"
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{
				Variant: arc.TextSource{Text: text.Text{Raw: fn(g.Name)}},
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

	It("Should edit the Arc text that names a path below a channel folder that it "+
		"renames", func(ctx SpecContext) {
		g, a, fn := createNamed(ctx)
		u := newUser(ctx, grant(update, g.ResourceID(), a.ResourceID()))
		name := UniqueChannelName()
		MustSucceed(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
			Key:     g.Key,
			Actions: []group.Action{setName(name)},
		}))
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
		Expect(ok).To(BeTrue())
		Expect(src.Source).To(Equal(fn(name)))
	})

	DescribeTable(
		"Should refuse a rename whose text edit the subject cannot make, and "+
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
				Actions: []group.Action{setName(UniqueChannelName())},
			})).Error().To(match)
			src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src.Source).To(Equal(fn(g.Name)))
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
})
