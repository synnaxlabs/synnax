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

	It("Should edit the Arc text that names a path below a channel folder that it "+
		"renames", func(ctx SpecContext) {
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
		u := newUser(ctx, grant(update, g.ResourceID(), a.ResourceID()))
		name := UniqueChannelName()
		MustSucceed(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
			Key:     g.Key,
			Actions: []group.Action{setName(name)},
		}))
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
		Expect(ok).To(BeTrue())
		Expect(src).To(Equal(fn(name)))
	})

	It("Should refuse a group that does not exist", func(ctx SpecContext) {
		u := newUser(ctx, grant(update, groups))
		Expect(dispatch(AuthedCtx(ctx, u), apigroup.DispatchRequest{
			Key:     uuid.New(),
			Actions: []group.Action{setName("missing")},
		})).Error().To(MatchError(query.ErrNotFound))
	})
})
