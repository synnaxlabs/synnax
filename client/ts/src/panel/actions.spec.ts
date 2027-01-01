// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { panel } from "@/panel";
import type { resource } from "@/resource";

const a = uuid.create();
const b = uuid.create();
const c = uuid.create();
const z = uuid.create();
const missing = uuid.create();

const viewTab = (key: string, type: string = "selector"): panel.Tab => ({
  variant: "view",
  key,
  type,
});

const lineplotID = (key: string): resource.ID => ({ type: "lineplot", key });

const resourceTab = (key: string, resourceKey: string = key): panel.ResourceTab => ({
  variant: "resource",
  key,
  resource: lineplotID(resourceKey),
});

const leaf = (...tabKeys: string[]): panel.Node => ({
  variant: "leaf",
  tabs: tabKeys.map((key) => viewTab(key)),
});

const split = (
  direction: "x" | "y",
  size: number,
  first: panel.Node,
  last: panel.Node,
): panel.Node => ({ variant: "split", direction, size, first, last });

const state = (root: panel.Node): panel.Panel => ({
  key: "00000000-0000-0000-0000-000000000000",
  handle: "panel",
  name: "panel",
  root,
});

const asSplit = (node: panel.Node): panel.SplitNode => {
  expect(node.variant).toEqual("split");
  return node as panel.SplitNode;
};

const tabKeys = (node: panel.Node | undefined): string[] =>
  node?.variant === "leaf" ? node.tabs.map((t) => t.key) : [];

describe("reduceAll", () => {
  describe("moveTab", () => {
    it("should move a tab within the same leaf to a new index", () => {
      const { next } = panel.reduceAll(state(leaf(a, b, c)), [
        panel.moveTab({ key: a, targetLeaf: panel.ROOT_NODE_KEY, index: 2 }),
      ]);
      expect(tabKeys(next.root)).toEqual([b, a, c]);
    });

    it("should move a tab to the end of its own leaf when dropped past the last tab", () => {
      const { next } = panel.reduceAll(state(leaf(a, b, c)), [
        panel.moveTab({ key: a, targetLeaf: panel.ROOT_NODE_KEY, index: 3 }),
      ]);
      expect(tabKeys(next.root)).toEqual([b, c, a]);
    });

    it("should collapse the source split when moving the last tab out of a side", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.moveTab({ key: a, targetLeaf: 3, index: 0 }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should split the target leaf and move the tab into the new sibling when location is present", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.moveTab({ key: b, targetLeaf: panel.ROOT_NODE_KEY, location: "right" }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("x");
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
    });

    it("should not split the target leaf when the moved tab is missing", () => {
      const initial = state(leaf(a, b));
      const { next, targets } = panel.reduceAll(initial, [
        panel.moveTab({
          key: missing,
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);
      expect(next).toBe(initial);
      expect(targets).toEqual([]);
    });

    it("should place the new sibling first for a top location", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.moveTab({ key: b, targetLeaf: panel.ROOT_NODE_KEY, location: "top" }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("y");
      expect(tabKeys(root.first)).toEqual([b]);
      expect(tabKeys(root.last)).toEqual([a]);
    });

    it("should no-op when moving a leaf's only tab to an edge of its own leaf", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.moveTab({ key: a, targetLeaf: panel.ROOT_NODE_KEY, location: "left" }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a]);
    });

    it("should place the tab directly in the target leaf for a center location", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.moveTab({ key: a, targetLeaf: 3, location: "center" }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([b, a]);
    });
  });

  describe("splitTab", () => {
    it("should split the tab off into a new sibling pane to the right for direction x", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.splitTab({ key: b, direction: "x" }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("x");
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
    });

    it("should split the tab off into a new sibling pane below for direction y", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.splitTab({ key: b, direction: "y" }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("y");
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
    });

    it("should resolve the tab's own leaf in a nested tree", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a, b), leaf(c))), [
        panel.splitTab({ key: a, direction: "x" }),
      ]);
      const root = asSplit(next.root);
      const firstChild = asSplit(root.first);
      expect(tabKeys(firstChild.first)).toEqual([b]);
      expect(tabKeys(firstChild.last)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([c]);
    });

    it("should no-op when the tab is the only tab in its leaf", () => {
      const prev = state(leaf(a));
      const { next } = panel.reduceAll(prev, [
        panel.splitTab({ key: a, direction: "x" }),
      ]);
      expect(next).toBe(prev);
    });

    it("should no-op when no tab matches the key", () => {
      const prev = state(leaf(a, b));
      const { next } = panel.reduceAll(prev, [
        panel.splitTab({ key: z, direction: "x" }),
      ]);
      expect(next).toBe(prev);
    });
  });

  describe("resizeSplit", () => {
    it("should return the same state reference when the size is unchanged", () => {
      const prev = state(split("x", 0.5, leaf(a), leaf(b)));
      const { next } = panel.reduceAll(prev, [
        panel.resizeSplit({ split: panel.ROOT_NODE_KEY, size: 0.5 }),
      ]);
      expect(next).toBe(prev);
    });

    it("should resize the split when the size differs", () => {
      const prev = state(split("x", 0.5, leaf(a), leaf(b)));
      const { next } = panel.reduceAll(prev, [
        panel.resizeSplit({ split: panel.ROOT_NODE_KEY, size: 0.7 }),
      ]);
      expect(next).not.toBe(prev);
      expect(asSplit(next.root).size).toEqual(0.7);
    });
  });

  describe("insertTabs", () => {
    it("should split the target leaf and insert into the new sibling when location is present", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.insertTabs({
          tabs: [viewTab(b)],
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "bottom",
        }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("y");
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
    });

    it("should insert directly into the target leaf for a center location", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.insertTabs({
          tabs: [viewTab(b)],
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "center",
        }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should degrade an edge insert into an empty leaf to a direct insert", () => {
      const { next } = panel.reduceAll(state(leaf()), [
        panel.insertTabs({
          tabs: [viewTab(a)],
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a]);
    });

    it("should insert into the leaf holding targetTab when set", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.insertTabs({ tabs: [viewTab(c)], targetTab: b }),
      ]);
      const root = asSplit(next.root);
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b, c]);
    });

    it("should default to the first leaf in traversal order when no target is set", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.insertTabs({ tabs: [viewTab(c)] }),
      ]);
      const root = asSplit(next.root);
      expect(tabKeys(root.first)).toEqual([a, c]);
      expect(tabKeys(root.last)).toEqual([b]);
    });

    it("should default to the root leaf when no target is set on a single-leaf tree", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.insertTabs({ tabs: [viewTab(b)] }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should refresh an existing tab's content in place when no placement is given", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.insertTabs({ tabs: [resourceTab(b)] }),
      ]);
      const root = asSplit(next.root);
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
      expect(panel.findTab(next.root, b)).toEqual(resourceTab(b));
    });

    it("should not duplicate an existing tab when no placement is given", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.insertTabs({ tabs: [resourceTab(a)] }),
      ]);
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should no-op when the resource already backs a different tab", () => {
      const prev = state({ variant: "leaf", tabs: [resourceTab(a), viewTab(b)] });
      const { next } = panel.reduceAll(prev, [
        panel.insertTabs({ tabs: [resourceTab(c, a)] }),
      ]);
      expect(next).toBe(prev);
    });

    it("should insert a tab for the same resource of another Core", () => {
      const far: panel.Tab = { ...resourceTab(c, a), core: missing };
      const prev = state({ variant: "leaf", tabs: [resourceTab(a)] });
      const { next } = panel.reduceAll(prev, [panel.insertTabs({ tabs: [far] })]);
      expect(panel.tabs(next?.root)).toEqual([resourceTab(a), far]);
    });

    it("should no-op even when the duplicate insert carries a placement", () => {
      const prev = state({ variant: "leaf", tabs: [resourceTab(a), viewTab(b)] });
      const { next } = panel.reduceAll(prev, [
        panel.insertTabs({
          tabs: [resourceTab(c, a)],
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);
      expect(next).toBe(prev);
    });

    it("should no-op when a singleton view of the same type already exists", () => {
      const prev = state({ variant: "leaf", tabs: [viewTab(a, "range_explorer")] });
      const { next } = panel.reduceAll(prev, [
        panel.insertTabs({ tabs: [viewTab(b, "range_explorer")], singleton: true }),
      ]);
      expect(next).toBe(prev);
    });

    it("should dedupe a singleton view across a split", () => {
      const prev = state(
        split("x", 0.5, leaf(a), {
          variant: "leaf",
          tabs: [viewTab(b, "range_explorer")],
        }),
      );
      const { next } = panel.reduceAll(prev, [
        panel.insertTabs({ tabs: [viewTab(c, "range_explorer")], singleton: true }),
      ]);
      expect(next).toBe(prev);
    });

    it("should insert a singleton view when no view of that type exists", () => {
      const { next } = panel.reduceAll(
        state({ variant: "leaf", tabs: [viewTab(a, "docs")] }),
        [panel.insertTabs({ tabs: [viewTab(b, "range_explorer")], singleton: true })],
      );
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should allow a duplicate view type when singleton is unset", () => {
      const { next } = panel.reduceAll(
        state({ variant: "leaf", tabs: [viewTab(a, "range_explorer")] }),
        [panel.insertTabs({ tabs: [viewTab(b, "range_explorer")] })],
      );
      expect(tabKeys(next.root)).toEqual([a, b]);
    });

    it("should relocate an existing tab and refresh its content when a placement is given", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.insertTabs({
          tabs: [resourceTab(b)],
          targetLeaf: panel.ROOT_NODE_KEY,
          location: "right",
        }),
      ]);
      const root = asSplit(next.root);
      expect(root.direction).toEqual("x");
      expect(tabKeys(root.first)).toEqual([a]);
      expect(tabKeys(root.last)).toEqual([b]);
      expect(panel.findTab(next.root, b)).toEqual(resourceTab(b));
    });

    it("should reorder an existing tab within its leaf when only an index is given", () => {
      const { next } = panel.reduceAll(state(leaf(a, b, c)), [
        panel.insertTabs({ tabs: [viewTab(c)], index: 0 }),
      ]);
      expect(tabKeys(next.root)).toEqual([c, a, b]);
    });

    it("should move an existing tab into the leaf holding targetTab without duplicating it", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
        panel.insertTabs({ tabs: [viewTab(a)], targetTab: b }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([b, a]);
    });

    describe("target hints", () => {
      it("should fall back to the first leaf when targetTab matches no tab", () => {
        const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
          panel.insertTabs({ tabs: [viewTab(c)], targetTab: z }),
        ]);
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a, c]);
        expect(tabKeys(root.last)).toEqual([b]);
      });

      it("should fall back to the first leaf when targetLeaf resolves to nothing", () => {
        const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
          panel.insertTabs({ tabs: [viewTab(c)], targetLeaf: 128 }),
        ]);
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a, c]);
        expect(tabKeys(root.last)).toEqual([b]);
      });

      it("should fall back to the first leaf when targetLeaf resolves to a split", () => {
        const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b))), [
          panel.insertTabs({ tabs: [viewTab(c)], targetLeaf: panel.ROOT_NODE_KEY }),
        ]);
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a, c]);
        expect(tabKeys(root.last)).toEqual([b]);
      });

      // The location belongs to the leaf the caller pointed at. Once that leaf is
      // gone the tabs still land, but the fallback leaf is not split: the user never
      // aimed at its edge.
      it("should drop the location along with a stale targetLeaf", () => {
        const { next } = panel.reduceAll(state(leaf(a)), [
          panel.insertTabs({ tabs: [viewTab(b)], targetLeaf: 128, location: "right" }),
        ]);
        expect(next.root.variant).toEqual("leaf");
        expect(tabKeys(next.root)).toEqual([a, b]);
      });

      it("should still split when a location is given with no target at all", () => {
        const { next } = panel.reduceAll(state(leaf(a)), [
          panel.insertTabs({ tabs: [viewTab(b)], location: "right" }),
        ]);
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a]);
        expect(tabKeys(root.last)).toEqual([b]);
      });
    });

    describe("batches", () => {
      it("should insert every tab into one leaf in order", () => {
        const { next } = panel.reduceAll(state(leaf(a)), [
          panel.insertTabs({ tabs: [viewTab(b), viewTab(c)] }),
        ]);
        expect(next.root.variant).toEqual("leaf");
        expect(tabKeys(next.root)).toEqual([a, b, c]);
      });

      it("should split once and fill the new half with the whole batch", () => {
        const { next } = panel.reduceAll(state(leaf(a)), [
          panel.insertTabs({
            tabs: [viewTab(b), viewTab(c)],
            targetLeaf: panel.ROOT_NODE_KEY,
            location: "right",
          }),
        ]);
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a]);
        expect(tabKeys(root.last)).toEqual([b, c]);
      });

      it("should position the first tab at the index and keep the rest behind it", () => {
        const { next } = panel.reduceAll(state(leaf(a, z)), [
          panel.insertTabs({ tabs: [viewTab(b), viewTab(c)], index: 1 }),
        ]);
        expect(tabKeys(next.root)).toEqual([a, b, c, z]);
      });

      it("should skip a duplicate and still land the rest of the batch", () => {
        const { next } = panel.reduceAll(
          state({ variant: "leaf", tabs: [resourceTab(a)] }),
          [panel.insertTabs({ tabs: [resourceTab(z, a), viewTab(b)] })],
        );
        expect(tabKeys(next.root)).toEqual([a, b]);
      });

      it("should report only the tabs that landed as targets", () => {
        const { targets } = panel.reduceAll(
          state({ variant: "leaf", tabs: [resourceTab(a)] }),
          [panel.insertTabs({ tabs: [resourceTab(z, a), viewTab(b)] })],
        );
        expect(targets).toEqual([b]);
      });

      it("should collapse a resource repeated within one batch to a single tab", () => {
        const { next } = panel.reduceAll(state(leaf()), [
          panel.insertTabs({ tabs: [resourceTab(b, a), resourceTab(c, a)] }),
        ]);
        expect(tabKeys(next.root)).toEqual([b]);
      });

      it("should collapse a singleton view repeated within one batch to a single tab", () => {
        const { next } = panel.reduceAll(state(leaf()), [
          panel.insertTabs({
            tabs: [viewTab(b, "range_explorer"), viewTab(c, "range_explorer")],
            singleton: true,
          }),
        ]);
        expect(tabKeys(next.root)).toEqual([b]);
      });

      // The split is deferred to the first tab that lands, so a batch the reducer
      // skips entirely must not leave a stranded empty pane behind.
      it("should leave no empty pane when every tab in a placed batch is a duplicate", () => {
        const prev = state({ variant: "leaf", tabs: [resourceTab(a), resourceTab(b)] });
        const { next } = panel.reduceAll(prev, [
          panel.insertTabs({
            tabs: [resourceTab(z, a), resourceTab(c, b)],
            targetLeaf: panel.ROOT_NODE_KEY,
            location: "right",
          }),
        ]);
        expect(next).toBe(prev);
      });

      it("should split for the first tab that lands when an earlier one was skipped", () => {
        const { next } = panel.reduceAll(
          state({ variant: "leaf", tabs: [resourceTab(a)] }),
          [
            panel.insertTabs({
              tabs: [resourceTab(z, a), viewTab(b)],
              targetLeaf: panel.ROOT_NODE_KEY,
              location: "right",
            }),
          ],
        );
        const root = asSplit(next.root);
        expect(tabKeys(root.first)).toEqual([a]);
        expect(tabKeys(root.last)).toEqual([b]);
      });

      it("should no-op on an empty batch", () => {
        const prev = state(leaf(a));
        const { next } = panel.reduceAll(prev, [panel.insertTabs({ tabs: [] })]);
        expect(next).toBe(prev);
      });

      it("should append when the index is past the leaf's end", () => {
        const { next } = panel.reduceAll(state(leaf(a)), [
          panel.insertTabs({
            tabs: [viewTab(b)],
            targetLeaf: panel.ROOT_NODE_KEY,
            index: 5,
          }),
        ]);
        expect(tabKeys(next.root)).toEqual([a, b]);
      });

      it("should keep a relocated tab when the index is past the end", () => {
        const { next } = panel.reduceAll(state(leaf(a, b)), [
          panel.insertTabs({
            tabs: [viewTab(a)],
            targetLeaf: panel.ROOT_NODE_KEY,
            index: 2,
          }),
        ]);
        expect(tabKeys(next.root)).toEqual([b, a]);
      });
      it("should collapse a split whose sides both empty when its tabs move out", () => {
        const { next } = panel.reduceAll(
          state(split("x", 0.5, leaf(c), split("y", 0.5, leaf(a), leaf(b)))),
          [
            panel.insertTabs({
              tabs: [viewTab(a), viewTab(b)],
              targetLeaf: 2,
            }),
          ],
        );
        expect(next.root.variant).toEqual("leaf");
        expect(tabKeys(next.root)).toEqual([c, a, b]);
      });
    });
  });

  describe("removeTab", () => {
    it("should collapse the split when removing a side's last tab", () => {
      const { next } = panel.reduceAll(state(split("x", 0.5, leaf(a), leaf(b, c))), [
        panel.removeTab({ key: a }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([b, c]);
    });
  });

  describe("setTabResource", () => {
    it("should swap a view tab to the resource in place", () => {
      const { next } = panel.reduceAll(state(leaf(a, b)), [
        panel.setTabResource({ key: a, resource: lineplotID(c) }),
      ]);
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a, b]);
      expect(panel.findTab(next.root, a)).toEqual(resourceTab(a, c));
    });

    it("should no-op when the resource already backs a different tab", () => {
      const prev = state({ variant: "leaf", tabs: [resourceTab(a), viewTab(b)] });
      const { next } = panel.reduceAll(prev, [
        panel.setTabResource({ key: b, resource: lineplotID(a) }),
      ]);
      expect(next).toBe(prev);
    });

    it("should swap the resource of another Core to the same resource of this Core", () => {
      const far: panel.Tab = { ...resourceTab(a, c), core: missing };
      const { next } = panel.reduceAll(state({ variant: "leaf", tabs: [far] }), [
        panel.setTabResource({ key: a, resource: lineplotID(c) }),
      ]);
      expect(panel.tabs(next.root)).toEqual([resourceTab(a, c)]);
    });

    it("should not count a tab of another Core as a tab of the resource", () => {
      const far: panel.Tab = { ...resourceTab(a, c), core: missing };
      const prev = state({ variant: "leaf", tabs: [far, viewTab(b)] });
      const { next } = panel.reduceAll(prev, [
        panel.setTabResource({ key: b, resource: lineplotID(c) }),
      ]);
      expect(panel.tabs(next.root)).toEqual([far, resourceTab(b, c)]);
    });

    it("should be a no-op when no tab matches the key", () => {
      const prev = state(leaf(a, b));
      const { next } = panel.reduceAll(prev, [
        panel.setTabResource({ key: missing, resource: lineplotID(c) }),
      ]);
      expect(next).toBe(prev);
    });
  });

  describe("setTabView", () => {
    it("should swap a resource tab to the view in place", () => {
      const view = { type: "docs" };
      const { next } = panel.reduceAll(
        state({ variant: "leaf", tabs: [resourceTab(a), viewTab(b)] }),
        [panel.setTabView({ key: a, view })],
      );
      expect(next.root.variant).toEqual("leaf");
      expect(tabKeys(next.root)).toEqual([a, b]);
      expect(panel.findTab(next.root, a)).toEqual({ variant: "view", key: a, ...view });
    });

    it("should be a no-op when no tab matches the key", () => {
      const prev = state(leaf(a, b));
      const { next } = panel.reduceAll(prev, [
        panel.setTabView({ key: missing, view: { type: "docs" } }),
      ]);
      expect(next).toBe(prev);
    });
  });

  describe("setIcon", () => {
    it("should set the panel's icon", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.setIcon({ icon: "valve" }),
      ]);
      expect(next.icon).toEqual("valve");
    });

    it("should reset the icon when the payload holds none", () => {
      const { next } = panel.reduceAll({ ...state(leaf(a)), icon: "valve" }, [
        panel.setIcon({}),
      ]);
      expect(next.icon).toBeUndefined();
    });
  });

  describe("setColor", () => {
    it("should set the color of the panel's icon", () => {
      const { next } = panel.reduceAll(state(leaf(a)), [
        panel.setColor({ color: { type: "fixed", value: "#dc136c" } }),
      ]);
      expect(next.color).toEqual({ type: "fixed", value: color.construct("#dc136c") });
    });

    it("should reset the color when the payload holds none", () => {
      const prev = {
        ...state(leaf(a)),
        color: { type: "fixed" as const, value: color.construct("#dc136c") },
      };
      const { next } = panel.reduceAll(prev, [panel.setColor({})]);
      expect(next.color).toBeUndefined();
    });
  });
});

describe("set of the name", () => {
  it("should set the name and return an inverse that restores it", () => {
    const doc = { ...state(leaf()), name: "before" };
    const { next, inverse, targets } = panel.reduceAll(doc, [
      panel.set({ path: ["name"], value: "after" }),
    ]);
    expect(next.name).toEqual("after");
    expect(targets).toEqual(["name"]);
    expect(panel.reduceAll(next, inverse).next).toEqual(doc);
  });
});

describe("project patches", () => {
  const P1 = "11111111-1111-4111-8111-111111111111";
  const P2 = "22222222-2222-4222-8222-222222222222";
  it("should clear the project with a set of null, as the Core sends it", () => {
    const doc = { ...state(leaf()), project: P1 };
    const { next } = panel.reduceAll(doc, [
      panel.set({ path: ["project"], value: null }),
    ]);
    expect(next).not.toHaveProperty("project");
  });
  it("should move the document into the project", () => {
    const doc = { ...state(leaf("a")), project: P1 };
    expect(
      panel.reduceAll(doc, [panel.set({ path: ["project"], value: P2 })]).next.project,
    ).toEqual(P2);
  });
  it("should refuse a set of a group", () => {
    expect(() =>
      panel.reduceAll(state(leaf()), [panel.set({ path: ["group"], value: P1 })]),
    ).toThrow('no editable field at "group"');
  });
});
