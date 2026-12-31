// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dashed name upgrade", func() {
	open := func(ctx context.Context, n testutil.Node) *service.Layer {
		GinkgoHelper()
		return MustOpenContext(layer.Open(ctx, n))
	}

	// readsOf returns the keys of the channels that the program of the Arc with key
	// reads.
	readsOf := func(ctx context.Context, l *service.Layer, key arc.Key) []channel.Key {
		GinkgoHelper()
		automation := MustSucceed(l.Arc.CompileProgram(ctx, key))
		keys := make(set.Set[channel.Key])
		for _, node := range automation.Program.Nodes {
			for k := range node.Channels.Read {
				keys.Add(channel.Key(k))
			}
		}
		return keys.Slice()
	}

	It("Should quote a dashed name that the upgrade does not rename", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"pt-01", "doubled"},
			func(cs []channelv1.Channel) { cs[1].Expression = "return pt-01 * 2" },
		)
		module := storeModule(ctx, n, "export func f() f32 { return pt-01 }")
		arcs := storeArcs(
			ctx,
			n,
			[]string{"x := pt-01 * 2"},
			[]string{"{ return pt-01 }"},
		)
		l := open(ctx, n)
		Expect(handlesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("pt-01"))
		Expect(expressionOf(ctx, n, stored[1].Key())).To(Equal("return 'pt-01' * 2"))
		Expect(sourceOf(ctx, n, module)).
			To(Equal("export func f() f32 { return 'pt-01' }"))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := 'pt-01' * 2"))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return 'pt-01' }"))
		Expect(readsOf(ctx, l, arcs[0])).To(ConsistOf(stored[0].Key()))
	})

	DescribeTable("Should write in quotes the path of a channel in a folder",
		func(ctx SpecContext, name, place, expected string) {
			n := testutil.NewNode(ctx)
			f := folder(place)
			storeV062(
				ctx,
				n,
				[]string{name},
				func(cs []channelv1.Channel) { cs[0].Group = &f.Key },
				f,
			)
			arcs := storeArcs(ctx, n, []string{"x := " + name + " * 2"}, nil)
			l := open(ctx, n)
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := " + expected + " * 2"))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		},
		Entry("with a dash in the channel name", "pt-01", "plant", `'plant.pt-01'`),
		Entry("with a dash in the folder name", "pt", "rig-1", `'rig-1.pt'`),
		Entry("with a line break in the folder name", "pt", "rig\n1", `'rig\n1.pt'`),
	)

	It("Should leave a subtraction that no channel name holds", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"a", "b", "pt-01", "less"},
			func(cs []channelv1.Channel) {
				cs[3].Expression = "return a - b + a-b"
			},
		)
		open(ctx, n)
		Expect(expressionOf(ctx, n, stored[3].Key())).To(Equal("return a - b + a-b"))
	})

	DescribeTable(
		"Should warn once for the missing quotes of a dashed name in text that "+
			"does not parse, also when the upgrade renames no channel",
		func(ctx SpecContext, folders ...groupv1.Group) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"pt-01"}, func(cs []channelv1.Channel) {
				for _, f := range folders {
					cs[0].Group = &f.Key
				}
			}, folders...)
			arcs := storeArcs(ctx, n, []string{"x := := pt-01"}, nil)
			open(ctx, n)
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := := pt-01"))
			Expect(
				statusDescriptions(
					ctx,
					n,
					"Kept a channel name without quotes in text",
				),
			).
				To(ConsistOf(
					`The text of Arc "text" uses channel "pt-01" without quotes at ` +
						`line 1, column 9. The upgrade did not add them, because the ` +
						`text does not parse, or its names do not bind. To use the ` +
						`channel, write 'pt-01' there, or its path when the channel is ` +
						`in a folder.`,
				))
			Expect(channelv1.StagedTextSites(n.DB)).To(BeEmpty())
		},
		Entry("at the top level"),
		Entry("in a folder", folder("plant")),
	)

	// importText imports a v0.62 file of the Arc type t named name that holds raw.
	importText := func(
		ctx context.Context,
		n testutil.Node,
		l *service.Layer,
		t, name, raw string,
	) arc.Key {
		GinkgoHelper()
		env := imex.Envelope{Version: 4, Type: t, Name: name}
		Expect(env.Encode(map[string]any{
			"source": map[string]any{"mode": "text", "text": text.Text{Raw: raw}},
		})).To(Succeed())
		var id resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = l.ImEx.Import(ctx, tx, WireRoundTrip(env), imex.ImportOptions{
				Parent: resource.ID{Type: resource.TypeProject, Key: "parent"},
				Allows: func(access.Action, resource.ID) bool { return true },
			})
			return err
		})).To(Succeed())
		return MustSucceed(uuid.Parse(id.Key))
	}

	It("Should quote a dashed name in an imported v0.62 Arc file", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(ctx, n, []string{"pt-01"}, func([]channelv1.Channel) {})
		l := open(ctx, n)
		key := importText(ctx, n, l, "arc", "dashed", "x := pt-01 * 2")
		Expect(sourceOf(ctx, n, key)).To(Equal("x := 'pt-01' * 2"))
		Expect(readsOf(ctx, l, key)).To(ConsistOf(stored[0].Key()))
	})

	It("Should compile an imported v0.62 Arc file that uses a dashed export of a "+
		"module file imported before it", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l := open(ctx, n)
		module := importText(
			ctx, n, l, "arc-module", "lib",
			"export func my-fn() f64 {\n    return 1.0\n}",
		)
		automation := importText(
			ctx, n, l, "arc", "uses lib", "import lib\nx := lib.my-fn()",
		)
		Expect(sourceOf(ctx, n, module)).
			To(Equal("export func my_fn() f64 {\n    return 1.0\n}"))
		Expect(sourceOf(ctx, n, automation)).
			To(Equal("import lib\nx := lib.my_fn()"))
		MustSucceed(l.Arc.CompileProgram(ctx, automation))
	})

	It("Should write a new name for a dashed local in stored text", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"tank-pt"}, func([]channelv1.Channel) {})
		arcs := storeArcs(
			ctx,
			n,
			[]string{"func my-fn(x f32) f32 {\n    return x\n}\ny := my-fn(tank-pt)"},
			nil,
		)
		l := open(ctx, n)
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
			"func my_fn(x f32) f32 {\n    return x\n}\ny := my_fn('tank-pt')",
		))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})
})
