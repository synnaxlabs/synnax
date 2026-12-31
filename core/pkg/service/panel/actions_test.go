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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// tabResource is the resource ID the tab helper derives from a tab key, so each
// tab in a fixture backs a distinct resource.
func tabResource(key uuid.UUID) resource.ID {
	return resource.ID{Type: "lineplot", Key: key.String()}
}

// tab constructs a resource Tab with a fixed UUID and a key-derived resource. Tests
// use the UUID directly to assert on tab identity.
func tab(key uuid.UUID) panel.Tab {
	return panel.Tab{Variant: panel.ResourceTab{Key: key, Resource: tabResource(key)}}
}

// farTab constructs a Tab for the resource of key on the Core of the cluster core.
func farTab(tabKey, key, core uuid.UUID) panel.Tab {
	return panel.Tab{Variant: panel.ResourceTab{
		Key:      tabKey,
		Resource: tabResource(key),
		Core:     &core,
	}}
}

// viewTab constructs a view Tab with a fixed UUID and an inline view of the given type.
func viewTab(key uuid.UUID, viewType string) panel.Tab {
	return panel.Tab{Variant: panel.ViewTab{Key: key, Type: viewType}}
}

// leafNode wraps a tab list as a leaf node.
func leafNode(tabs ...panel.Tab) panel.Node {
	return panel.Node{Variant: panel.LeafNode{
		Tabs: append([]panel.Tab{}, tabs...),
	}}
}

// splitNode wraps two child nodes as a split node.
func splitNode(dir spatial.Direction, size float64, first, last panel.Node) panel.Node {
	return panel.Node{Variant: panel.SplitNode{
		Direction: dir,
		Size:      size,
		First:     first,
		Last:      last,
	}}
}

// asLeaf returns the leaf variant of n and whether n is a leaf.
func asLeaf(n panel.Node) (panel.LeafNode, bool) {
	v, ok := n.Variant.(panel.LeafNode)
	return v, ok
}

// asSplit returns the split variant of n and whether n is a split.
func asSplit(n panel.Node) (panel.SplitNode, bool) {
	v, ok := n.Variant.(panel.SplitNode)
	return v, ok
}

// tabKeys returns the keys of the tabs in n's leaf, in order, or nil when n is
// not a leaf.
func tabKeys(n panel.Node) []uuid.UUID {
	leaf, ok := asLeaf(n)
	if !ok {
		return nil
	}
	keys := make([]uuid.UUID, len(leaf.Tabs))
	for i, t := range leaf.Tabs {
		keys[i] = t.Key()
	}
	return keys
}

// tabByKey returns the tab with the given key found anywhere in n, and whether
// it was found.
func tabByKey(n panel.Node, key uuid.UUID) (panel.Tab, bool) {
	switch v := n.Variant.(type) {
	case panel.LeafNode:
		for _, t := range v.Tabs {
			if t.Key() == key {
				return t, true
			}
		}
		return panel.Tab{}, false
	case panel.SplitNode:
		if t, ok := tabByKey(v.First, key); ok {
			return t, true
		}
		return tabByKey(v.Last, key)
	default:
		return panel.Tab{}, false
	}
}

var _ = Describe("Actions", func() {
	var (
		tab1 uuid.UUID
		tab2 uuid.UUID
		tab3 uuid.UUID
	)
	BeforeEach(func() {
		tab1 = uuid.New()
		tab2 = uuid.New()
		tab3 = uuid.New()
	})

	Describe("SetPayload", func() {
		It("Should replace the panel's name", func() {
			p := panel.Panel{Name: "Before", Root: leafNode()}
			next := MustSucceed(panel.SetPayload{
				Path:  []string{"name"},
				Value: "After",
			}.Handle(p))
			Expect(next.Name).To(Equal("After"))
			Expect(next.Root).To(Equal(p.Root))
		})

		It("Should reject a path to another field", func() {
			p := panel.Panel{Name: "Before", Root: leafNode()}
			Expect(panel.SetPayload{Path: []string{"icon"}, Value: "valve"}.Handle(p)).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring(`[icon]: the path names no editable field`),
				),
			))
		})
	})

	Describe("RemovePayload", func() {
		It("Should reject a remove of the name", func() {
			p := panel.Panel{Name: "Before", Root: leafNode()}
			Expect(panel.RemovePayload{Key: "name"}.Handle(p)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("[name]: the document requires a value")),
			))
		})
	})

	Describe("InsertPayload", func() {
		It("Should reject an insert into the name", func() {
			p := panel.Panel{Name: "Before", Root: leafNode()}
			Expect(panel.InsertPayload{
				Path:  []string{"name"},
				Value: map[string]any{"key": "a"},
			}.Handle(p)).Error().To(MatchError(
				ContainSubstring("[name]: the value is not a list"),
			))
		})
	})

	Describe("MovePayload", func() {
		It("Should reject a move in the name", func() {
			p := panel.Panel{Name: "Before", Root: leafNode()}
			Expect(panel.MovePayload{Path: []string{"name"}, Key: "a"}.Handle(p)).
				Error().
				To(MatchError(ContainSubstring("[name]: the value is not a list")))
		})
	})

	Describe("SetIcon", func() {
		It("Should set the panel's icon", func() {
			p := panel.Panel{Root: leafNode()}
			next := MustSucceed(panel.SetIconPayload{Icon: new("valve")}.Handle(p))
			Expect(next.Icon).To(HaveValue(Equal("valve")))
		})

		It("Should reset the icon when the payload holds none", func() {
			p := panel.Panel{Root: leafNode(), Icon: new("valve")}
			next := MustSucceed(panel.SetIconPayload{}.Handle(p))
			Expect(next.Icon).To(BeNil())
		})
	})

	Describe("SetColor", func() {
		It("Should set the color of the panel's icon", func() {
			p := panel.Panel{Root: leafNode()}
			c := fixedColor("#dc136c")
			next := MustSucceed(panel.SetColorPayload{Color: c}.Handle(p))
			Expect(next.Color).To(Equal(c))
		})

		It("Should reset the color when the payload holds none", func() {
			p := panel.Panel{Root: leafNode(), Color: fixedColor("#dc136c")}
			next := MustSucceed(panel.SetColorPayload{}.Handle(p))
			Expect(next.Color).To(BeNil())
		})
	})

	Describe("InsertTabs", func() {
		It("Should insert a tab into the root leaf at the given index", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab3))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(tab2)},
				TargetLeaf: new(int32(1)),
				Index:      new(int32(1)),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2, tab3}))
		})

		It("Should append when index is absent", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(tab2)},
				TargetLeaf: new(int32(1)),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
		})

		It(
			"Should split the target leaf and insert into the new sibling when location is present",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab2)},
					TargetLeaf: new(int32(1)),
					Location:   new(spatial.LocationBottom),
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(split.Direction).To(Equal(spatial.DirectionY))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It("Should place the new sibling first for a left location", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(tab2)},
				TargetLeaf: new(int32(1)),
				Location:   new(spatial.LocationLeft),
			}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(split.Direction).To(Equal(spatial.DirectionX))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab2}))
			Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab1}))
		})

		It(
			"Should place the tab directly in the target leaf for a center location",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab2)},
					TargetLeaf: new(int32(1)),
					Location:   new(spatial.LocationCenter),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
			},
		)

		It(
			"Should degrade an edge insert into an empty leaf to a direct insert",
			func() {
				p := panel.Panel{Root: leafNode()}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab1)},
					TargetLeaf: new(int32(1)),
					Location:   new(spatial.LocationRight),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
			},
		)

		It("Should insert into the leaf holding TargetTab when set", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.5,
				leafNode(tab(tab1)),
				leafNode(tab(tab2)),
			)}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:      []panel.Tab{tab(tab3)},
				TargetTab: &tab2,
			}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
			Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2, tab3}))
		})

		It(
			"Should default to the first leaf in traversal order when no target is set",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2)),
				)}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{tab(tab3)},
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1, tab3}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It(
			"Should default to the root leaf when no target is set on a single-leaf tree",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{tab(tab2)},
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
			},
		)

		It(
			"Should refresh an existing tab's content in place when no placement is given",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(viewTab(tab2, "selector")),
				)}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{tab(tab2)},
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				refreshed := MustBeOK(tabByKey(next.Root, tab2))
				Expect(refreshed.Variant).To(Equal(panel.ResourceTab{
					Key:      tab2,
					Resource: tabResource(tab2),
				}))
			},
		)

		It("Should not duplicate an existing tab when no placement is given", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs: []panel.Tab{tab(tab1)},
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
		})

		It("Should insert a tab for the same resource of another Core", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), farTab(tab2, tab1, uuid.New()))}
			far := farTab(tab3, tab1, uuid.New())
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs: []panel.Tab{far},
			}.Handle(p))
			Expect(MustBeOK(asLeaf(next.Root)).Tabs).
				To(Equal(append(MustBeOK(asLeaf(p.Root)).Tabs, far)))
		})

		It("Should be a no-op when a tab shows the resource of the same Core", func() {
			core := uuid.New()
			p := panel.Panel{Root: leafNode(farTab(tab1, tab1, core))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs: []panel.Tab{farTab(tab2, tab1, core)},
			}.Handle(p))
			Expect(next).To(Equal(p))
		})

		It("Should be a no-op when the resource already backs a different tab", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
			duplicate := panel.Tab{Variant: panel.ResourceTab{
				Key:      tab3,
				Resource: tabResource(tab1),
			}}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs: []panel.Tab{duplicate},
			}.Handle(p))
			Expect(next).To(Equal(p))
		})

		It(
			"Should be a no-op even when the duplicate insert carries a placement",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
				duplicate := panel.Tab{Variant: panel.ResourceTab{
					Key:      tab3,
					Resource: tabResource(tab1),
				}}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:     []panel.Tab{duplicate},
					Location: new(spatial.LocationRight),
				}.Handle(p))
				Expect(next).To(Equal(p))
			},
		)

		It(
			"Should be a no-op when a singleton view of the same type already exists",
			func() {
				p := panel.Panel{Root: leafNode(viewTab(tab1, "range_explorer"))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:      []panel.Tab{viewTab(tab2, "range_explorer")},
					Singleton: new(true),
				}.Handle(p))
				Expect(next).To(Equal(p))
			},
		)

		It("Should dedupe a singleton view across a split", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.5,
				leafNode(tab(tab1)),
				leafNode(viewTab(tab2, "range_explorer")),
			)}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:      []panel.Tab{viewTab(tab3, "range_explorer")},
				Singleton: new(true),
			}.Handle(p))
			Expect(next).To(Equal(p))
		})

		It("Should insert a singleton view when no view of that type exists", func() {
			p := panel.Panel{Root: leafNode(viewTab(tab1, "docs"))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:      []panel.Tab{viewTab(tab2, "range_explorer")},
				Singleton: new(true),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
		})

		It(
			"Should refresh a singleton view in place when its own key is reinserted",
			func() {
				p := panel.Panel{Root: leafNode(viewTab(tab1, "range_explorer"))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:      []panel.Tab{viewTab(tab1, "range_explorer")},
					Singleton: new(true),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
			},
		)

		It("Should allow a duplicate view type when singleton is unset", func() {
			p := panel.Panel{Root: leafNode(viewTab(tab1, "range_explorer"))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs: []panel.Tab{viewTab(tab2, "range_explorer")},
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
		})

		It(
			"Should relocate an existing tab and refresh its content when a placement is given",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), viewTab(tab2, "selector"))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab2)},
					TargetLeaf: new(int32(1)),
					Location:   new(spatial.LocationRight),
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(split.Direction).To(Equal(spatial.DirectionX))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				refreshed := MustBeOK(tabByKey(next.Root, tab2))
				Expect(refreshed.Variant).To(Equal(panel.ResourceTab{
					Key:      tab2,
					Resource: tabResource(tab2),
				}))
			},
		)

		It(
			"Should reorder an existing tab within its leaf when only an index is given",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2), tab(tab3))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:  []panel.Tab{tab(tab3)},
					Index: new(int32(0)),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab3, tab1, tab2}))
			},
		)

		It(
			"Should move an existing tab into the leaf holding TargetTab without duplicating it",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2)),
				)}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:      []panel.Tab{tab(tab1)},
					TargetTab: &tab2,
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab1}))
			},
		)

		Describe("Target hints", func() {
			It(
				"Should fall back to the first leaf when TargetTab matches no tab",
				func() {
					p := panel.Panel{Root: splitNode(
						spatial.DirectionX, 0.5,
						leafNode(tab(tab1)),
						leafNode(tab(tab2)),
					)}
					missing := uuid.New()
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:      []panel.Tab{tab(tab3)},
						TargetTab: &missing,
					}.Handle(p))
					split := MustBeOK(asSplit(next.Root))
					Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1, tab3}))
					Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				},
			)

			It(
				"Should fall back to the first leaf when TargetLeaf resolves to nothing",
				func() {
					p := panel.Panel{Root: splitNode(
						spatial.DirectionX, 0.5,
						leafNode(tab(tab1)),
						leafNode(tab(tab2)),
					)}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:       []panel.Tab{tab(tab3)},
						TargetLeaf: new(int32(128)),
					}.Handle(p))
					split := MustBeOK(asSplit(next.Root))
					Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1, tab3}))
					Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				},
			)

			It(
				"Should fall back to the first leaf when TargetLeaf resolves to a split",
				func() {
					p := panel.Panel{Root: splitNode(
						spatial.DirectionX, 0.5,
						leafNode(tab(tab1)),
						leafNode(tab(tab2)),
					)}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:       []panel.Tab{tab(tab3)},
						TargetLeaf: new(int32(1)),
					}.Handle(p))
					split := MustBeOK(asSplit(next.Root))
					Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1, tab3}))
					Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				},
			)

			// The location belongs to the leaf the caller pointed at. Once that leaf
			// is gone the tabs still land, but the fallback leaf is not split: the
			// user never aimed at its edge.
			It("Should drop the location along with a stale TargetLeaf", func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab2)},
					TargetLeaf: new(int32(128)),
					Location:   new(spatial.LocationRight),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
			})

			It(
				"Should still split when a location is given with no target at all",
				func() {
					p := panel.Panel{Root: leafNode(tab(tab1))}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:     []panel.Tab{tab(tab2)},
						Location: new(spatial.LocationRight),
					}.Handle(p))
					split := MustBeOK(asSplit(next.Root))
					Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
					Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				},
			)
		})

		Describe("Batches", func() {
			It("Should insert every tab into one leaf in order", func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{tab(tab2), tab(tab3)},
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2, tab3}))
			})

			It("Should split once and fill the new half with the whole batch", func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs:       []panel.Tab{tab(tab2), tab(tab3)},
					TargetLeaf: new(int32(1)),
					Location:   new(spatial.LocationRight),
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2, tab3}))
			})

			It(
				"Should position the first tab at the index and keep the rest behind it",
				func() {
					last := uuid.New()
					p := panel.Panel{Root: leafNode(tab(tab1), tab(last))}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:  []panel.Tab{tab(tab2), tab(tab3)},
						Index: new(int32(1)),
					}.Handle(p))
					Expect(
						tabKeys(next.Root),
					).To(Equal([]uuid.UUID{tab1, tab2, tab3, last}))
				},
			)

			It("Should skip a duplicate and still land the rest of the batch", func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				duplicate := panel.Tab{Variant: panel.ResourceTab{
					Key:      tab3,
					Resource: tabResource(tab1),
				}}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{duplicate, tab(tab2)},
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
			})

			It(
				"Should collapse a resource repeated within one batch to a single tab",
				func() {
					p := panel.Panel{Root: leafNode()}
					repeat := panel.Tab{Variant: panel.ResourceTab{
						Key:      tab3,
						Resource: tabResource(tab2),
					}}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs: []panel.Tab{tab(tab2), repeat},
					}.Handle(p))
					Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2}))
				},
			)

			It("Should collapse a singleton view repeated within one batch", func() {
				p := panel.Panel{Root: leafNode()}
				next := MustSucceed(panel.InsertTabsPayload{
					Tabs: []panel.Tab{
						viewTab(tab1, "range_explorer"),
						viewTab(tab2, "range_explorer"),
					},
					Singleton: new(true),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
			})

			// The split is deferred to the first tab that lands, so a batch the
			// reducer skips entirely leaves no stranded empty pane behind.
			It(
				"Should leave no empty pane when every tab in a placed batch is a duplicate",
				func() {
					p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
					dup1 := panel.Tab{Variant: panel.ResourceTab{
						Key:      tab3,
						Resource: tabResource(tab1),
					}}
					dup2 := panel.Tab{Variant: panel.ResourceTab{
						Key:      uuid.New(),
						Resource: tabResource(tab2),
					}}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:       []panel.Tab{dup1, dup2},
						TargetLeaf: new(int32(1)),
						Location:   new(spatial.LocationRight),
					}.Handle(p))
					Expect(next).To(Equal(p))
				},
			)

			It(
				"Should split for the first tab that lands when an earlier one was skipped",
				func() {
					p := panel.Panel{Root: leafNode(tab(tab1))}
					duplicate := panel.Tab{Variant: panel.ResourceTab{
						Key:      tab3,
						Resource: tabResource(tab1),
					}}
					next := MustSucceed(panel.InsertTabsPayload{
						Tabs:       []panel.Tab{duplicate, tab(tab2)},
						TargetLeaf: new(int32(1)),
						Location:   new(spatial.LocationRight),
					}.Handle(p))
					split := MustBeOK(asSplit(next.Root))
					Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
					Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
				},
			)

			It("Should be a no-op on an empty batch", func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.InsertTabsPayload{}.Handle(p))
				Expect(next).To(Equal(p))
			})
		})

		It("Should append when the index is past the leaf's end", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(tab2)},
				TargetLeaf: new(int32(1)),
				Index:      new(int32(5)),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
		})

		It("Should keep a relocated tab when the index is past the end", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
			next := MustSucceed(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(tab1)},
				TargetLeaf: new(int32(1)),
				Index:      new(int32(2)),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab1}))
		})

		It("Should error when the tree holds no leaf to fall back to", func() {
			Expect(panel.InsertTabsPayload{
				Tabs:       []panel.Tab{tab(uuid.New())},
				TargetLeaf: new(int32(7)),
			}.Handle(panel.Panel{Root: panel.Node{}})).Error().
				To(MatchError(ContainSubstring("invalid node path")))
		})
	})

	Describe("RemoveTab", func() {
		It(
			"Should remove the tab without collapsing when the leaf retains tabs",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
				next := MustSucceed(panel.RemoveTabPayload{Key: tab1}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It(
			"Should leave an empty leaf in place when there is no sibling to collapse into",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.RemoveTabPayload{Key: tab1}.Handle(p))
				leaf := MustBeOK(asLeaf(next.Root))
				Expect(leaf.Tabs).To(BeEmpty())
			},
		)

		It(
			"Should collapse the parent split when the leaf empties and the sibling is non-empty",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2), tab(tab3)),
				)}
				next := MustSucceed(panel.RemoveTabPayload{Key: tab1}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab3}))
			},
		)

		It("Should collapse a nested split toward the surviving sibling", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionY, 0.5,
				splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2)),
				),
				leafNode(tab(tab3)),
			)}
			next := MustSucceed(panel.RemoveTabPayload{Key: tab1}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab2}))
		})

		It("Should return ErrTabNotFound when no tab matches the key", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			Expect(panel.RemoveTabPayload{Key: uuid.New()}.Handle(p)).Error().
				To(MatchError(ContainSubstring("tab not found in tree")))
		})
	})

	Describe("MoveTab", func() {
		It("Should move a tab within the same leaf to a new index", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2), tab(tab3))}
			next := MustSucceed(panel.MoveTabPayload{
				Key: tab1, TargetLeaf: 1, Index: new(int32(2)),
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab1, tab3}))
		})

		It(
			"Should move a tab to the end of its own leaf when dropped past the last tab",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2), tab(tab3))}
				next := MustSucceed(panel.MoveTabPayload{
					Key: tab1, TargetLeaf: 1, Index: new(int32(3)),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab3, tab1}))
			},
		)

		It("Should move a tab across leaves of the same split", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.5,
				leafNode(tab(tab1), tab(tab2)),
				leafNode(tab(tab3)),
			)}
			next := MustSucceed(panel.MoveTabPayload{
				Key: tab1, TargetLeaf: 3, Index: new(int32(0)),
			}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab2}))
			Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab1, tab3}))
		})

		It("Should append a tab moved to another leaf past that leaf's end", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.5,
				leafNode(tab(tab1), tab(tab2)),
				leafNode(tab(tab3)),
			)}
			next := MustSucceed(panel.MoveTabPayload{
				Key: tab1, TargetLeaf: 3, Index: new(int32(5)),
			}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab2}))
			Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab3, tab1}))
		})

		It(
			"Should collapse the source split when moving the last tab out of a side",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2)),
				)}
				next := MustSucceed(panel.MoveTabPayload{
					Key: tab1, TargetLeaf: 3, Index: new(int32(0)),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1, tab2}))
			},
		)

		It(
			"Should split the target leaf and move the tab into the new sibling when location is present",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
				next := MustSucceed(panel.MoveTabPayload{
					Key:        tab2,
					TargetLeaf: 1,
					Location:   new(spatial.LocationRight),
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(split.Direction).To(Equal(spatial.DirectionX))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It(
			"Should no-op when moving a leaf's only tab to an edge of its own leaf",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(panel.MoveTabPayload{
					Key:        tab1,
					TargetLeaf: 1,
					Location:   new(spatial.LocationLeft),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
			},
		)

		It("Should split when the target leaf's only tab is a different tab", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.5,
				leafNode(tab(tab1)),
				leafNode(tab(tab2)),
			)}
			next := MustSucceed(panel.MoveTabPayload{
				Key:        tab1,
				TargetLeaf: 3,
				Location:   new(spatial.LocationTop),
			}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
			Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			Expect(split.Direction).To(Equal(spatial.DirectionY))
		})

		It("Should return ErrTabNotFound when no tab matches the key", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			Expect(
				panel.MoveTabPayload{
					Key:        uuid.New(),
					TargetLeaf: 1,
					Index:      new(int32(0)),
				}.Handle(
					p,
				),
			).Error().
				To(MatchError(ContainSubstring("tab not found in tree")))
		})

		It(
			"Should place the tab directly in the target leaf for a center location",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1)),
					leafNode(tab(tab2)),
				)}
				next := MustSucceed(panel.MoveTabPayload{
					Key:        tab1,
					TargetLeaf: 3,
					Location:   new(spatial.LocationCenter),
				}.Handle(p))
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab2, tab1}))
			},
		)
	})

	Describe("SplitTab", func() {
		It(
			"Should split the tab off into a new sibling pane to the right for direction x",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
				next := MustSucceed(panel.SplitTabPayload{
					Key:       tab2,
					Direction: spatial.DirectionX,
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(split.Direction).To(Equal(spatial.DirectionX))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It(
			"Should split the tab off into a new sibling pane below for direction y",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
				next := MustSucceed(panel.SplitTabPayload{
					Key:       tab2,
					Direction: spatial.DirectionY,
				}.Handle(p))
				split := MustBeOK(asSplit(next.Root))
				Expect(split.Direction).To(Equal(spatial.DirectionY))
				Expect(tabKeys(split.First)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(split.Last)).To(Equal([]uuid.UUID{tab2}))
			},
		)

		It(
			"Should resolve the tab's own leaf in a nested tree without disturbing siblings",
			func() {
				p := panel.Panel{Root: splitNode(
					spatial.DirectionX, 0.5,
					leafNode(tab(tab1), tab(tab2)),
					leafNode(tab(tab3)),
				)}
				next := MustSucceed(panel.SplitTabPayload{
					Key:       tab1,
					Direction: spatial.DirectionX,
				}.Handle(p))
				outer := MustBeOK(asSplit(next.Root))
				inner := MustBeOK(asSplit(outer.First))
				Expect(tabKeys(inner.First)).To(Equal([]uuid.UUID{tab2}))
				Expect(tabKeys(inner.Last)).To(Equal([]uuid.UUID{tab1}))
				Expect(tabKeys(outer.Last)).To(Equal([]uuid.UUID{tab3}))
			},
		)

		It("Should no-op when the tab is the only tab in its leaf", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			next := MustSucceed(panel.SplitTabPayload{
				Key:       tab1,
				Direction: spatial.DirectionX,
			}.Handle(p))
			Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
		})

		It("Should return ErrTabNotFound when no tab matches the key", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), tab(tab2))}
			Expect(
				panel.SplitTabPayload{
					Key:       uuid.New(),
					Direction: spatial.DirectionX,
				}.Handle(
					p,
				),
			).Error().
				To(MatchError(ContainSubstring("tab not found in tree")))
		})
	})

	Describe("ResizeSplit", func() {
		It("Should update the size ratio of the split at the given path", func() {
			p := panel.Panel{Root: splitNode(
				spatial.DirectionX, 0.3,
				leafNode(tab(tab1)),
				leafNode(tab(tab2)),
			)}
			next := MustSucceed(panel.ResizeSplitPayload{Split: 1, Size: 0.7}.Handle(p))
			split := MustBeOK(asSplit(next.Root))
			Expect(split.Size).To(Equal(0.7))
		})

		DescribeTable("Should error on bad inputs",
			func(p panel.Panel, payload panel.ResizeSplitPayload, expected string) {
				Expect(
					payload.Handle(p),
				).Error().
					To(MatchError(ContainSubstring(expected)))
			},
			Entry("path does not resolve",
				panel.Panel{Root: leafNode()},
				panel.ResizeSplitPayload{Split: 7, Size: 0.5},
				"invalid node path",
			),
			Entry("path resolves to a leaf",
				panel.Panel{Root: leafNode(tab(uuid.New()))},
				panel.ResizeSplitPayload{Split: 1, Size: 0.5},
				"node at path is not a split",
			),
		)
	})

	Describe("SetResourceTab", func() {
		It("Should swap a view tab to the resource in place", func() {
			p := panel.Panel{Root: leafNode(viewTab(tab1, "selector"))}
			next := MustSucceed(
				panel.SetTabResourcePayload{
					Key:      tab1,
					Resource: tabResource(tab2),
				}.Handle(
					p,
				),
			)
			leaf := MustBeOK(asLeaf(next.Root))
			Expect(leaf.Tabs[0]).To(Equal(panel.Tab{Variant: panel.ResourceTab{
				Key:      tab1,
				Resource: tabResource(tab2),
			}}))
		})

		It(
			"Should replace an existing resource without changing the tab's identity",
			func() {
				p := panel.Panel{Root: leafNode(tab(tab1))}
				next := MustSucceed(
					panel.SetTabResourcePayload{
						Key:      tab1,
						Resource: tabResource(tab3),
					}.Handle(
						p,
					),
				)
				Expect(tabKeys(next.Root)).To(Equal([]uuid.UUID{tab1}))
				refreshed := MustBeOK(tabByKey(next.Root, tab1))
				Expect(refreshed.Variant).To(Equal(panel.ResourceTab{
					Key:      tab1,
					Resource: tabResource(tab3),
				}))
			},
		)

		It("Should swap the resource of another Core to the same resource of this Core",
			func() {
				p := panel.Panel{Root: leafNode(farTab(tab1, tab3, uuid.New()))}
				next := MustSucceed(panel.SetTabResourcePayload{
					Key:      tab1,
					Resource: tabResource(tab3),
				}.Handle(p))
				Expect(MustBeOK(tabByKey(next.Root, tab1)).Variant).
					To(Equal(panel.ResourceTab{
						Key:      tab1,
						Resource: tabResource(tab3),
					}))
			},
		)

		It("Should not count a tab of another Core as a tab of the resource", func() {
			far := farTab(tab1, tab3, uuid.New())
			p := panel.Panel{Root: leafNode(far, viewTab(tab2, "selector"))}
			next := MustSucceed(panel.SetTabResourcePayload{
				Key:      tab2,
				Resource: tabResource(tab3),
			}.Handle(p))
			Expect(MustBeOK(asLeaf(next.Root)).Tabs).To(Equal([]panel.Tab{
				far,
				{Variant: panel.ResourceTab{Key: tab2, Resource: tabResource(tab3)}},
			}))
		})

		It("Should be a no-op when the resource already backs another tab", func() {
			p := panel.Panel{Root: leafNode(tab(tab1), viewTab(tab2, "selector"))}
			next := MustSucceed(
				panel.SetTabResourcePayload{
					Key:      tab2,
					Resource: tabResource(tab1),
				}.Handle(
					p,
				),
			)
			Expect(next).To(Equal(p))
		})

		It("Should return ErrTabNotFound when no tab matches the key", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			Expect(
				panel.SetTabResourcePayload{
					Key:      uuid.New(),
					Resource: tabResource(tab2),
				}.Handle(
					p,
				),
			).Error().To(MatchError(ContainSubstring("tab not found in tree")))
		})
	})

	Describe("SetViewTab", func() {
		It("Should swap a resource tab to the view in place", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			view := panel.View{Type: "docs"}
			next := MustSucceed(
				panel.SetTabViewPayload{Key: tab1, View: view}.Handle(p),
			)
			leaf := MustBeOK(asLeaf(next.Root))
			Expect(leaf.Tabs[0]).To(Equal(panel.Tab{Variant: panel.ViewTab{
				Key:  tab1,
				View: view,
			}}))
		})

		It("Should return ErrTabNotFound when no tab matches the key", func() {
			p := panel.Panel{Root: leafNode(tab(tab1))}
			view := panel.View{Type: "docs"}
			Expect(
				panel.SetTabViewPayload{Key: uuid.New(), View: view}.Handle(p),
			).Error().
				To(MatchError(ContainSubstring("tab not found in tree")))
		})
	})
})
