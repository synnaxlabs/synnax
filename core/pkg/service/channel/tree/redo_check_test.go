// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: writes after a prepare", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		svc   *tree.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc = layer.Tree
	})

	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	// createNamed creates a virtual channel named name in the folder g, or at the top
	// for nil.
	createNamed := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Handle: name, DataType: telem.Float32T, Virtual: true}
		if g != nil {
			ch.Group = &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createArc := func(ctx SpecContext, body string) {
		GinkgoHelper()
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "func a() f64 {\n    return " + body + "\n}",
			}}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
	}
	deleteChannel := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	// renameGroup returns the plans of the rename of the folder f before write commits,
	// and after it with the pass that a prepare made before it and with no pass.
	renameGroup := func(
		ctx SpecContext,
		f group.Group,
		write func(),
	) (before, prepared, cold impact.Plan) {
		GinkgoHelper()
		name := UniqueChannelName()
		pass := MustSucceed(svc.Prepare(ctx, svc.ChangeGroupHandle(f.Key, name)))
		before = MustSucceed(svc.Plan(
			ctx, db, svc.ChangeGroupHandle(f.Key, name), pass, impact.PlanOptions{},
		))
		write()
		prepared = MustSucceed(svc.Plan(
			ctx, db, svc.ChangeGroupHandle(f.Key, name), pass, impact.PlanOptions{},
		))
		cold = MustSucceed(svc.Plan(
			ctx, db, svc.ChangeGroupHandle(f.Key, name), nil, impact.PlanOptions{},
		))
		return before, prepared, cold
	}

	It("Should plan a folder rename as with no pass after a delete of the channel "+
		"that a holder's path names", func(ctx SpecContext) {
		f := createFolder(ctx)
		z := createNamed(ctx, UniqueChannelName(), &f)
		createArc(ctx, f.Name+"."+z.Handle)
		drop := func() { deleteChannel(ctx, z.Key()) }
		before, prepared, cold := renameGroup(ctx, f, drop)
		Expect(cold).ToNot(Equal(before))
		Expect(prepared).To(Equal(cold))
	})

	It("Should plan a folder rename as with no pass after a delete of the channel "+
		"that a calculation's path names", func(ctx SpecContext) {
		f := createFolder(ctx)
		z := createNamed(ctx, UniqueChannelName(), &f)
		calc := calculation.Calculation{Expression: "return " + f.Name + "." + z.Handle}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Handle: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		drop := func() { deleteChannel(ctx, z.Key()) }
		before, prepared, cold := renameGroup(ctx, f, drop)
		// The calculation's read of z keeps a tombstone at its path, so the rename
		// edits the path as it did before the delete.
		Expect(MustSucceed(layer.Channel.Tombstones(ctx, db, f.Key))).
			To(ContainElement(HaveField("Key", z.Key())))
		Expect(cold).To(Equal(before))
		Expect(prepared).To(Equal(cold))
	})
})
