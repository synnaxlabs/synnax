// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v6 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v6"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func resourceTab(t resource.Type) v6.Tab {
	return v6.Tab{Variant: v6.ResourceTab{
		TabBase:  v6.TabBase{Key: uuid.New()},
		Resource: resource.ID{Type: t, Key: uuid.New().String()},
	}}
}

func viewTab(viewType string) v6.Tab {
	return v6.Tab{Variant: v6.ViewTab{
		TabBase: v6.TabBase{Key: uuid.New()},
		View:    v6.View{Type: viewType},
	}}
}

func leaf(tabs ...v6.Tab) v6.Node {
	return v6.Node{Variant: v6.LeafNode{Tabs: tabs}}
}

func split(first, last v6.Node) v6.Node {
	return v6.Node{Variant: v6.SplitNode{
		Direction: spatial.DirectionX,
		Size:      0.5,
		First:     first,
		Last:      last,
	}}
}

var _ = Describe("RangeAliasTabsMigration", func() {
	migrate := func(ctx SpecContext, p v6.Panel) v6.Panel {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		Expect(gorp.WrapWriter[v6.Key, *v6.Panel](db).Set(ctx, &p)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Panel",
			Migrations: []gorp.Migration{v6.RangeAliasTabsMigration},
		})).To(Succeed())
		var out v6.Panel
		Expect(gorp.BindValue(gorp.NewRetrieve[v6.Key, *v6.Panel]().
			Where(gorp.MatchKeys[v6.Key, *v6.Panel](p.Key)), &out).
			Exec(ctx, db)).To(Succeed())
		return out
	}

	It("Should remove each tab that shows a range alias", func(ctx SpecContext) {
		log := resourceTab(resource.TypeLog)
		p := v6.Panel{
			Key:  uuid.New(),
			Name: "Ops",
			Root: v6.Node{Variant: v6.LeafNode{
				Tabs: []v6.Tab{resourceTab("range-alias"), log},
			}},
		}
		Expect(migrate(ctx, p).Root).
			To(Equal(v6.Node{Variant: v6.LeafNode{Tabs: []v6.Tab{log}}}))
	})

	It("Should leave a panel with no range alias tab unchanged", func(
		ctx SpecContext,
	) {
		p := v6.Panel{
			Key:  uuid.New(),
			Name: "Ops",
			Root: v6.Node{Variant: v6.LeafNode{
				Tabs: []v6.Tab{resourceTab(resource.TypeSchematic)},
			}},
		}
		Expect(migrate(ctx, p)).To(Equal(p))
	})
})

var _ = Describe("StripTabs", func() {
	isDocs := func(t v6.Tab) bool {
		view, ok := t.Variant.(v6.ViewTab)
		return ok && view.Type == "docs"
	}

	It("Should remove each tab that drop matches at every depth", func() {
		selector := viewTab("selector")
		n := split(
			leaf(viewTab("docs"), selector),
			split(leaf(viewTab("docs")), leaf()),
		)
		Expect(v6.StripTabs(&n, isDocs)).To(BeTrue())
		emptied := v6.Node{Variant: v6.LeafNode{Tabs: []v6.Tab{}}}
		Expect(n).To(Equal(split(leaf(selector), split(emptied, leaf()))))
	})

	It("Should report no change for a node with no variant", func() {
		var n v6.Node
		Expect(v6.StripTabs(&n, isDocs)).To(BeFalse())
	})

	It("Should report no change when drop matches no tab", func() {
		n := split(leaf(viewTab("selector")), leaf())
		want := n
		Expect(v6.StripTabs(&n, isDocs)).To(BeFalse())
		Expect(n).To(Equal(want))
	})
})
