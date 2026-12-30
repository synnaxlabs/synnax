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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Typed channel read upgrade", func() {
	// storeRaw stores the v0.62 channel "raw" in the folder "plant".
	storeRaw := func(ctx SpecContext, n testutil.Node, others ...string) {
		GinkgoHelper()
		f := folder("plant")
		storeV062(ctx, n, append([]string{"raw"}, others...),
			func(cs []channelv1.Channel) { cs[0].Group = &f.Key }, f)
	}

	DescribeTable("Should remove the type and still write the path of the channel",
		func(ctx SpecContext, old, expected string) {
			n := testutil.NewNode(ctx)
			storeRaw(ctx, n, "pt-01")
			arcs := storeArcs(ctx, n, []string{old}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		},
		Entry("of a calculation", "x f32 := raw * 2", "x := plant.raw * 2"),
		Entry("of a value with a different unit",
			"x f32 kPa := raw * 1psi", "x := f32 kPa(plant.raw * 1psi)"),
		Entry("of a dashed name", "x f32 := pt-01 * 2", "x := 'pt-01' * 2"),
	)

	It("Should remove the type in a module and in an Arc that imports it", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeRaw(ctx, n)
		// The Arc has the lower key in some runs, so it can come before the module.
		arcs := storeArcs(ctx, n, []string{"import m\ny f32 := m.x + 1"}, nil)
		module := storeModule(ctx, n, "export x f32 := raw * 2")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, module)).To(Equal("export x := plant.raw * 2"))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("import m\ny := m.x + 1"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	DescribeTable("Should open and keep a text",
		func(ctx SpecContext, old string) {
			n := testutil.NewNode(ctx)
			storeRaw(ctx, n)
			arcs := storeArcs(ctx, n, []string{old}, nil)
			MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(old))
		},
		Entry("with a type of a plain value", "x f32 := 2 * 3"),
		Entry("that does not parse", "x f32 := := 2"),
	)

	It("Should remove the type in an imported v0.62 Arc file", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeRaw(ctx, n)
		l := MustOpenContext(layer.Open(ctx, n))
		env := imex.Envelope{Version: 4, Type: "arc", Name: "typed"}
		Expect(env.Encode(map[string]any{"source": map[string]any{
			"mode": "text", "text": text.Text{Raw: "x f32 := raw * 2"},
		}})).To(Succeed())
		var id resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = l.ImEx.Import(ctx, tx, WireRoundTrip(env), imex.ImportOptions{
				Parent: resource.ID{Type: resource.TypeProject, Key: "parent"},
				Allows: func(access.Action, resource.ID) bool { return true },
			})
			return err
		})).To(Succeed())
		key := MustSucceed(uuid.Parse(id.Key))
		Expect(sourceOf(ctx, n, key)).To(Equal("x := plant.raw * 2"))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
