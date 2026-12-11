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
	"context"
	"time"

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

var _ = Describe("Text pass", Ordered, func() {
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

	createFolder := func(ctx SpecContext, name string, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	// spaced returns a folder name with a space, which Arc cannot read in a path.
	spaced := func() string { return "rig " + UniqueChannelName() }
	// createData creates an indexed data channel named name in the folder g, or at the
	// top for nil.
	createData := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := channel.Channel{Name: name, DataType: telem.Float32T}
		if g != nil {
			idx.Group, data.Group = &g.Key, &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &idx); err != nil {
				return err
			}
			data.LocalIndex = idx.LocalKey
			return w.Create(ctx, &data)
		})).To(Succeed())
		return data
	}
	createIn := func(ctx SpecContext, g *group.Group) channel.Channel {
		GinkgoHelper()
		return createData(ctx, UniqueChannelName(), g)
	}
	// createCalculation creates a calculation of expression whose output is at the top.
	createCalculation := func(
		ctx SpecContext,
		expression string,
	) calculation.Calculation {
		GinkgoHelper()
		calc := calculation.Calculation{Expression: expression}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Name: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		return calc
	}
	textArc := func(raw string) arc.Arc {
		return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}}}
	}
	createArc := func(ctx SpecContext, raw string) resource.ID {
		GinkgoHelper()
		a := textArc(raw)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		return a.ResourceID()
	}
	// fn returns the text of an Arc function that returns body.
	fn := func(body string) string { return "func a() f64 {\n    return " + body + "\n}" }
	noted := func(id resource.ID, notes ...impact.Note) impact.Entry {
		return impact.Entry{Record: id, Effect: impact.EffectKeep, Notes: notes}
	}

	DescribeTable("Should note a bare name of a deleted channel only when Arc cannot "+
		"read its path", func(ctx SpecContext, unreadable bool) {
		name := UniqueChannelName()
		if unreadable {
			name = spaced()
		}
		f := createFolder(ctx, name, nil)
		ch := createIn(ctx, &f)
		a := createArc(ctx, fn(ch.Name))
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{channel.ResourceID(ch.Key())},
			impact.PlanOptions{},
		))
		if unreadable {
			Expect(planned.Entries).
				To(ContainElement(noted(a, impact.NoteBareRebind)))
		} else {
			Expect(planned.Entries).ToNot(ContainElement(HaveField("Record", a)))
		}
	},
		Entry("in a folder that Arc reads", false),
		Entry("in a folder whose name holds a space", true),
	)

	// planDelete plans the delete of ch.
	planDelete := func(ctx SpecContext, ch channel.Channel) impact.Plan {
		GinkgoHelper()
		return MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{channel.ResourceID(ch.Key())},
			impact.PlanOptions{},
		))
	}
	// scoped returns Arc text that holds name as a local variable in one function and
	// as a parameter in another, and with read, a bare read of the channel in a third.
	scoped := func(name string, read bool) string {
		src := "func a() f64 {\n    " + name + " := 1.0\n    return " + name + "\n}\n" +
			"func b(" + name + " f64) f64 {\n    return " + name + "\n}\n"
		if read {
			src += "func c() f64 {\n    return " + name + "\n}\n"
		}
		return src
	}

	DescribeTable("Should note a bare name of a deleted channel only where Arc binds "+
		"it to the channel", func(
		ctx SpecContext,
		src func(string) string,
		notes bool,
	) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, &f)
		a := createArc(ctx, src(ch.Name))
		entries := planDelete(ctx, ch).Entries
		if notes {
			Expect(entries).To(ContainElement(noted(a, impact.NoteBareRebind)))
		} else {
			Expect(entries).ToNot(ContainElement(HaveField("Record", a)))
		}
	},
		Entry("a local, a parameter, and a bare read",
			func(name string) string { return scoped(name, true) }, true),
		Entry("only a local and a parameter",
			func(name string) string { return scoped(name, false) }, false),
		Entry("text that does not parse",
			func(name string) string { return "x := := " + name + " +" }, true),
	)

	It("Should note a calculation whose expression holds a bare name of a deleted "+
		"channel", func(ctx SpecContext) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, &f)
		calc := createCalculation(ctx, "return "+ch.Name+" * 2")
		Expect(planDelete(ctx, ch).Entries).To(ContainElement(
			noted(calculation.ResourceID(calc.Key), impact.NoteBareRebind),
		))
	})

	It("Should not note a calculation that the delete of its output removes", func(
		ctx SpecContext,
	) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, &f)
		calc := createCalculation(ctx, "return "+ch.Name+" * 2")
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(ch.Key()),
				channel.ResourceID(calc.Output),
			},
			impact.PlanOptions{},
		))
		Expect(planned.Entries).ToNot(ContainElement(
			HaveField("Notes", ContainElement(impact.NoteBareRebind)),
		))
	})

	It("Should note a bare name of two deleted channels that share it", func(
		ctx SpecContext,
	) {
		f, g := createFolder(ctx, spaced(), nil), createFolder(ctx, spaced(), nil)
		lower, higher := createIn(ctx, &f), createIn(ctx, &g)
		// A v0.62 Core can store one name twice, and Arc binds the higher key.
		higher.Name = lower.Name
		Expect(gorp.WrapWriter[channel.Key, channel.Channel](db).Set(ctx, higher)).
			To(Succeed())
		a := createArc(ctx, fn(lower.Name))
		Expect(MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(lower.Key()),
				channel.ResourceID(higher.Key()),
			},
			impact.PlanOptions{},
		)).Entries).To(ContainElement(noted(a, impact.NoteBareRebind)))
	})

	It("Should note a bare name that the delete's own transaction wrote", func(
		ctx SpecContext,
	) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, &f)
		a := textArc(fn(ch.Name))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				tx,
				[]resource.ID{channel.ResourceID(ch.Key())},
				impact.PlanOptions{},
			))
			Expect(planned.Entries).
				To(ContainElement(noted(a.ResourceID(), impact.NoteBareRebind)))
			return nil
		})).To(Succeed())
	})

	It("Should lex the committed text when a refresh starts during the commit", func(
		ctx SpecContext,
	) {
		f := createFolder(ctx, spaced(), nil)
		ch := createIn(ctx, &f)
		a := textArc(fn(ch.Name))
		done := make(chan error, 1)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			gorp.BeforeCommit(tx, func(context.Context) error {
				go func() { done <- svc.Refresh(ctx) }()
				Consistently(done).WithTimeout(50 * time.Millisecond).
					ShouldNot(Receive())
				return nil
			})
			return nil
		})).To(Succeed())
		Eventually(done).Should(Receive(BeNil()))
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{channel.ResourceID(ch.Key())},
			impact.PlanOptions{},
		))
		Expect(planned.Entries).
			To(ContainElement(noted(a.ResourceID(), impact.NoteBareRebind)))
	})
})
