// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"fmt"
	"maps"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// bundleMember returns the envelope of a panel of a bundle with root and the fields of
// extra, as the exports of older Cores hold it.
func bundleMember(root panel.Node, extra map[string]any) imex.Envelope {
	GinkgoHelper()
	env := imex.Envelope{Version: versions.Latest, Type: "panel", Name: "Controls"}
	body := map[string]any{"root": root}
	maps.Copy(body, extra)
	Expect(env.Encode(body)).To(Succeed())
	return WireRoundTrip(env)
}

// bundleLeaf returns the envelope of a panel of a bundle with one leaf of tabs.
func bundleLeaf(tabs ...map[string]any) imex.Envelope {
	GinkgoHelper()
	env := imex.Envelope{Version: versions.Latest, Type: "panel", Name: "Controls"}
	Expect(env.Encode(map[string]any{
		"root": map[string]any{"variant": "leaf", "tabs": tabs},
	})).To(Succeed())
	return WireRoundTrip(env)
}

// bundleTab returns a tab of a bundle that shows the member at path.
func bundleTab(key uuid.UUID, path string) map[string]any {
	return map[string]any{
		"key": key.String(), "variant": "resource", "resource": path,
	}
}

var _ = Describe("DecodeBundle", func() {
	It("Should resolve resource paths back to resource IDs", func(ctx SpecContext) {
		first, second := uuid.New(), uuid.New()
		leaf := func(tab map[string]any) map[string]any {
			return map[string]any{"variant": "leaf", "tabs": []any{tab}}
		}
		env := imex.Envelope{Version: versions.Latest, Type: "panel", Name: "Controls"}
		Expect(env.Encode(map[string]any{"root": map[string]any{
			"variant":   "split",
			"direction": "x",
			"size":      0.5,
			"first":     leaf(bundleTab(first, "chamber_pressure.json")),
			"last":      leaf(bundleTab(second, "propulsion/pressurization.json")),
		}})).To(Succeed())
		minted := map[string]resource.ID{
			"chamber_pressure.json": {
				Type: resource.TypeLineplot, Key: uuid.New().String(),
			},
			"propulsion/pressurization.json": {
				Type: resource.TypeSchematic, Key: uuid.New().String(),
			},
		}
		decoded := MustSucceed(panel.DecodeBundle(ctx, WireRoundTrip(env), minted))
		Expect(decoded.Name).To(Equal("Controls"))
		split, ok := decoded.Root.Variant.(panel.SplitNode)
		Expect(ok).To(BeTrue())
		firstLeaf, ok := split.First.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(firstLeaf.Tabs).To(HaveLen(1))
		Expect(firstLeaf.Tabs[0].Key()).To(Equal(first))
		Expect(mustResource(firstLeaf.Tabs[0])).
			To(Equal(minted["chamber_pressure.json"]))
		lastLeaf, ok := split.Last.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(mustResource(lastLeaf.Tabs[0])).
			To(Equal(minted["propulsion/pressurization.json"]))
	})

	It("Should keep the panel's icon and color", func(ctx SpecContext) {
		c := fixedColor("#dc136c")
		env := bundleMember(leafNode(), map[string]any{"icon": "valve", "color": c})
		decoded := MustSucceed(panel.DecodeBundle(ctx, env, nil))
		Expect(decoded.Icon).To(HaveValue(Equal("valve")))
		Expect(decoded.Color).To(Equal(c))
	})

	It("Should import a v1 member, which holds no icon or color", func(
		ctx SpecContext,
	) {
		env := imex.Envelope{Version: 1, Type: "panel", Name: "Controls"}
		Expect(env.Encode(map[string]any{
			"root": map[string]any{"variant": "leaf", "tabs": []any{}},
		})).To(Succeed())
		decoded := MustSucceed(panel.DecodeBundle(ctx, WireRoundTrip(env), nil))
		Expect(decoded.Name).To(Equal("Controls"))
		Expect(decoded.Icon).To(BeNil())
		Expect(decoded.Color).To(BeNil())
	})

	It("Should migrate a v2 member's color to a fixed color with a byte alpha", func(
		ctx SpecContext,
	) {
		env := imex.Envelope{Version: 2, Type: "panel", Name: "Controls"}
		Expect(env.Encode(map[string]any{
			"root":  map[string]any{"variant": "leaf", "tabs": []any{}},
			"color": map[string]any{"r": 220, "g": 19, "b": 108, "a": 0.5},
		})).To(Succeed())
		decoded := MustSucceed(panel.DecodeBundle(ctx, WireRoundTrip(env), nil))
		Expect(decoded.Color).To(Equal(&color.Ref{
			Variant: color.FixedRef{Value: xcolor.Color{R: 220, G: 19, B: 108, A: 128}},
		}))
	})

	It("Should migrate a v5 member's color to a fixed color", func(ctx SpecContext) {
		env := imex.Envelope{Version: 5, Type: "panel", Name: "Controls"}
		Expect(env.Encode(map[string]any{
			"root":  map[string]any{"variant": "leaf", "tabs": []any{}},
			"color": xcolor.Color{R: 220, G: 19, B: 108, A: 128},
		})).To(Succeed())
		decoded := MustSucceed(panel.DecodeBundle(ctx, WireRoundTrip(env), nil))
		Expect(decoded.Color).To(Equal(&color.Ref{
			Variant: color.FixedRef{Value: xcolor.Color{R: 220, G: 19, B: 108, A: 128}},
		}))
	})

	It("Should pass view tabs through unchanged", func(ctx SpecContext) {
		env := bundleMember(leafNode(viewTab(uuid.New(), "docs")), nil)
		decoded := MustSucceed(panel.DecodeBundle(ctx, env, nil))
		leaf, ok := decoded.Root.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(leaf.Tabs).To(HaveLen(1))
		v, ok := leaf.Tabs[0].Variant.(panel.ViewTab)
		Expect(ok).To(BeTrue())
		Expect(v.Type).To(Equal("docs"))
	})

	It("Should remove Arc explorer tabs", func(ctx SpecContext) {
		docs := viewTab(uuid.New(), "docs")
		env := bundleMember(leafNode(viewTab(uuid.New(), "arc_explorer"), docs), nil)
		decoded := MustSucceed(panel.DecodeBundle(ctx, env, nil))
		Expect(decoded.Root).To(Equal(leafNode(docs)))
	})

	It("Should reject a path the reference table does not hold", func(
		ctx SpecContext,
	) {
		env := bundleLeaf(bundleTab(uuid.New(), "missing.json"))
		Expect(panel.DecodeBundle(ctx, env, nil)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`"missing.json"`)),
		))
	})

	It("Should reject a version newer than the panel schema", func(
		ctx SpecContext,
	) {
		env := imex.Envelope{
			Version: versions.Latest + 1, Type: "panel", Name: "Controls",
		}
		Expect(env.Encode(map[string]any{
			"root": map[string]any{"variant": "leaf", "tabs": []any{}},
		})).To(Succeed())
		Expect(panel.DecodeBundle(ctx, WireRoundTrip(env), nil)).Error().To(SatisfyAll(
			MatchError(ContainSubstring(fmt.Sprintf(
				`this Core supports "panel" up to version %d, `+
					"and the file has version %d",
				versions.Latest,
				versions.Latest+1,
			))),
		))
	})

	It("Should reject a resource tab without a path", func(ctx SpecContext) {
		env := imex.Envelope{Version: 0, Type: "panel", Name: "Controls"}
		Expect(env.Encode(map[string]any{
			"root": map[string]any{
				"variant": "leaf",
				"tabs": []any{map[string]any{
					"key":      uuid.New().String(),
					"variant":  "resource",
					"resource": 42,
				}},
			},
		})).To(Succeed())
		Expect(panel.DecodeBundle(ctx, WireRoundTrip(env), nil)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("holds no member path")),
		))
	})
})

// mustResource returns the resource ID behind a resource tab fixture.
func mustResource(t panel.Tab) resource.ID {
	GinkgoHelper()
	r, ok := t.Variant.(panel.ResourceTab)
	Expect(ok).To(BeTrue())
	return r.Resource
}
