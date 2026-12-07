// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { withMotion } from "@synnaxlabs/lyra/styletest";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { Diagram, Schematic as PSchematic } from "@synnaxlabs/pluto";
import { box, scheduler } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Schematic } from "@/feature/schematic";
import { Layers } from "@/feature/schematic/layers";
import {
  client,
  createValveNode,
  getElement,
  getLayer,
  getLayerCaret,
  getLayers,
  getLayersBody,
  getPane,
  preloadTab,
  queryLayer,
  readMenuLabels,
  renderSchematic,
  retrieveConfigs,
  SchematicBench,
  STUB_REGISTRY,
} from "@/feature/schematic/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  awaitTextEditingElement,
  commitTextEdit,
  dragOnto,
  getIconButton,
  HaulProvider,
  type TestStore,
} from "@/testutil";

const { Content } = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];
const { LINES } = PSchematic.Layers;
const FOLD = "console-schematic-layers-fold";
const UNFOLD = "console-schematic-layers-unfold";

interface Motion {
  name: string;
  duration: string;
  curve: string;
}

const motionOf = (el: Element): Motion =>
  withMotion(() => {
    const style = getComputedStyle(el);
    return {
      name: style.animationName,
      duration: style.animationDuration,
      curve: style.animationTimingFunction,
    };
  });

// The duration and curve of --pluto-dialog-animation, read from the theme.
const dialogMotion = (): Omit<Motion, "name"> => {
  const probe = document.createElement("div");
  probe.style.setProperty("animation", "var(--pluto-dialog-animation)");
  document.body.appendChild(probe);
  const { duration, curve } = motionOf(probe);
  probe.remove();
  return { duration, curve };
};

const group = (key: string): schematic.Node =>
  schematic.nodeZ.parse({
    key,
    position: { x: 0, y: 0 },
    config: PSchematic.Node.createConfig({ variant: "group_box" }),
  });

const valve = (key: string, x: number, label: string, parent?: string) => ({
  ...schematic.nodeZ.parse({
    key,
    position: { x, y: 0 },
    config: createValveNode({ label: { label } }),
  }),
  parent,
});

const pipe = (key: string, from: string, to: string): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: from, param: "1" },
    target: { node: to, param: "2" },
    config: { variant: "pipe" },
  });

// The group g holds a and b and the line between them. The top-level Lines item holds
// the line that leaves g and the line between the two free valves.
const NODES = [
  group("g"),
  valve("a", 0, "Inlet", "g"),
  valve("b", 200, "Outlet", "g"),
  valve("c", 400, "Vent"),
  valve("d", 600, "Drain"),
];
const EDGES = [pipe("ab", "a", "b"), pipe("bc", "b", "c"), pipe("cd", "c", "d")];

const InHaul = (): ReactElement => (
  <HaulProvider>
    <Content />
  </HaulProvider>
);

const renderLayers = async (selected: string[] = []) => {
  const rendered = await renderSchematic(InHaul, {
    schematic: { nodes: NODES, edges: EDGES },
    sessionState: { editable: true, selected },
    additionalRegistry: STUB_REGISTRY,
    visible: true,
  });
  await waitFor(() => getLayer("g"));
  return rendered;
};

const documentOf = (store: TestStore, key: string) =>
  documentIn(store.getState()[Session.Schematic.SLICE_NAME], key);

const selectedIn = (store: TestStore, key: string): string[] =>
  [...(documentOf(store, key)?.selected ?? [])].sort();

const isOpen = (key: string): boolean =>
  getLayer(key).getAttribute("aria-expanded") === "true";

const isSelected = (key: string): boolean =>
  getLayer(key).getAttribute("aria-selected") === "true";

const openMenu = async (target: HTMLElement): Promise<void> => {
  fireEvent.contextMenu(target);
  // The mode items resolve a permission query, so they prove the menu settled.
  await screen.findByRole("menuitem", { name: /able editing/, hidden: true });
};

const clickMenuItem = (name: string): void => {
  fireEvent.click(screen.getByRole("menuitem", { name, hidden: true }));
};

// The lock button of an unlocked item shows only on hover.
const lockButton = (name: string): HTMLElement =>
  screen.getByRole("button", { name, hidden: true });

const lockedIn = async (key: string, node: string): Promise<boolean> => {
  const { nodes } = await client.schematics.retrieve(key);
  return nodes.find((n) => n.key === node)?.locked ?? false;
};

preloadTab();

describe("Layers.Panel", () => {
  describe("selection", () => {
    it("should select what a group holds and open it on a click", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(getLayer("g"));
      await waitFor(() =>
        expect(selectedIn(store, key)).toEqual(["a", "ab", "b", "g"]),
      );
      expect(isOpen("g")).toBe(true);
      expect(isSelected("g")).toBe(true);
    });

    it("should only open and close a group on a click on its caret", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(getLayerCaret("g"));
      await waitFor(() => expect(isOpen("g")).toBe(true));
      fireEvent.click(getLayerCaret("g"));
      await waitFor(() => expect(isOpen("g")).toBe(false));
      expect(selectedIn(store, key)).toEqual([]);
    });

    it("should select the lines of a Lines item and take one out on a Cmd-click", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(getLayer(LINES));
      await waitFor(() => expect(selectedIn(store, key)).toEqual(["bc", "cd"]));
      expect(isSelected(LINES)).toBe(true);
      expect(isOpen(LINES)).toBe(true);
      fireEvent.click(getLayer("cd"), { ctrlKey: true });
      await waitFor(() => expect(selectedIn(store, key)).toEqual(["bc"]));
      expect(isSelected(LINES)).toBe(false);
    });

    it("should take a group's members out when a Cmd-click takes the group out", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(getLayer(LINES));
      await waitFor(() => expect(selectedIn(store, key)).toEqual(["bc", "cd"]));
      fireEvent.click(getLayer("g"), { ctrlKey: true });
      await waitFor(() =>
        expect(selectedIn(store, key)).toEqual(["a", "ab", "b", "bc", "cd", "g"]),
      );
      fireEvent.click(getLayer("g"), { ctrlKey: true });
      await waitFor(() => expect(selectedIn(store, key)).toEqual(["bc", "cd"]));
    });

    it("should add the range to a Shift-click with all that each item holds", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(getLayer("d"));
      await waitFor(() => expect(selectedIn(store, key)).toEqual(["d"]));
      fireEvent.click(getLayer("g"), { shiftKey: true });
      await waitFor(() =>
        expect(selectedIn(store, key)).toEqual(["a", "ab", "b", "c", "d", "g"]),
      );
      expect(isOpen("g")).toBe(false);
    });

    it("should open the groups that hold a selection made on the canvas", async () => {
      const { key, store } = await renderLayers();
      expect(isOpen("g")).toBe(false);
      act(() => {
        store.dispatch(Session.Schematic.setSelected({ key, selected: ["a"] }));
      });
      await waitFor(() => expect(isOpen("g")).toBe(true));
      expect(isSelected("a")).toBe(true);
    });

    it("should open the properties on a double-click", async () => {
      const { key, store } = await renderLayers();
      fireEvent.doubleClick(getLayer("c"));
      await waitFor(() =>
        expect(documentOf(store, key)?.toolbar.selectedTab).toBe("properties"),
      );
      expect(
        store.getState()[Session.Nav.SLICE_NAME].windows[MAIN_WINDOW]?.bottom.visible,
      ).toBe(true);
    });
  });

  describe("hover", () => {
    const outlined = (key: string): boolean =>
      getElement(key).querySelector(
        ":scope > .pluto-schematic__node--highlighted, .pluto-diagram-edge__band--highlighted",
      ) != null;

    it.each(["c", "g"])(
      "should outline item %s on the canvas until the pointer leaves",
      async (item) => {
        await renderLayers();
        fireEvent.mouseEnter(getLayer(item));
        await waitFor(() => expect(outlined(item)).toBe(true));
        expect(outlined("d")).toBe(false);
        fireEvent.mouseLeave(getLayer(item));
        await waitFor(() => expect(outlined(item)).toBe(false));
      },
    );

    it("should outline the lines of a Lines item", async () => {
      await renderLayers();
      fireEvent.mouseEnter(getLayer(LINES));
      await waitFor(() => expect(outlined("bc")).toBe(true));
      expect(outlined("cd")).toBe(true);
      expect(outlined("ab")).toBe(false);
      fireEvent.mouseLeave(getLayer(LINES));
      await waitFor(() => expect(outlined("bc")).toBe(false));
    });
  });

  describe("drag", () => {
    it("should move a symbol into a group on a drop over its middle", async () => {
      const { key, store } = await renderLayers();
      const target = getLayer("g");
      const { left, top, width, height } = target.getBoundingClientRect();
      dragOnto(getLayer("c"), target, { x: left + width / 2, y: top + height / 2 });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.find((n) => n.key === "c")?.parent).toBe("g");
      });
      // The dropped symbol is selected, and a selection made in the panel opens no
      // group, so c goes out of view inside g.
      await waitFor(() => expect(queryLayer("c")).toBeNull());
      expect(isOpen("g")).toBe(false);
      expect(selectedIn(store, key)).toEqual(["c"]);
    });

    it("should not drag a locked symbol or the members of a locked group", async () => {
      await renderLayers(["a"]);
      await waitFor(() => expect(isOpen("g")).toBe(true));
      expect(getLayer("c").draggable).toBe(true);
      expect(getLayer("a").draggable).toBe(true);
      fireEvent.click(lockButton("Lock Vent"));
      fireEvent.click(lockButton("Lock Group"));
      await waitFor(() => expect(getLayer("c").draggable).toBe(false));
      await waitFor(() => expect(getLayer("a").draggable).toBe(false));
      expect(getLayer("g").draggable).toBe(false);
      expect(getLayer("d").draggable).toBe(true);
    });
  });

  describe("lock", () => {
    it("should store the lock of a symbol and take it off on a second click", async () => {
      const { key } = await renderLayers();
      fireEvent.click(lockButton("Lock Vent"));
      await waitFor(async () => expect(await lockedIn(key, "c")).toBe(true));
      await waitFor(() => fireEvent.click(lockButton("Unlock Vent")));
      await waitFor(async () => expect(await lockedIn(key, "c")).toBe(false));
    });
  });

  describe("search", () => {
    it("should list the matches and their holders, and bring the tree back on Escape", async () => {
      await renderLayers();
      fireEvent.click(getIconButton(getLayers(), "search"));
      const field = screen.getByPlaceholderText("Search layers");
      fireEvent.change(field, { target: { value: "vent" } });
      await waitFor(() => expect(queryLayer("g")).toBeNull());
      expect(queryLayer("c")).not.toBeNull();
      expect(queryLayer("bc")).not.toBeNull();
      fireEvent.keyDown(field, { key: "Escape" });
      await waitFor(() => expect(queryLayer("g")).not.toBeNull());
      expect(queryLayer("bc")).toBeNull();
      expect(screen.queryByPlaceholderText("Search layers")).toBeNull();
    });
  });

  describe("menu", () => {
    it("should lead the menu of a group with the panel items", async () => {
      await renderLayers();
      fireEvent.click(getLayer("g"));
      await waitFor(() => expect(isOpen("g")).toBe(true));
      await openMenu(getLayer("g"));
      expect(readMenuLabels().slice(0, 2)).toEqual([
        ["Rename", "Zoom to selection", "Collapse all"],
        ["Cut", "Copy", "Paste", "Duplicate"],
      ]);
      clickMenuItem("Collapse all");
      await waitFor(() => expect(isOpen("g")).toBe(false));
    });

    it("should store the name of a renamed group", async () => {
      const { key } = await renderLayers();
      await openMenu(getLayer("g"));
      clickMenuItem("Rename");
      commitTextEdit(await awaitTextEditingElement(), "Pumps");
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).g).toMatchObject({ name: "Pumps" }),
      );
    });

    it("should store a renamed symbol as its label", async () => {
      const { key } = await renderLayers();
      await openMenu(getLayer("c"));
      clickMenuItem("Rename");
      commitTextEdit(await awaitTextEditingElement(), "Exhaust");
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).c).toMatchObject({
          label: { label: "Exhaust" },
        }),
      );
    });
  });

  describe("empty space", () => {
    it("should clear the selection on a click", async () => {
      const { key, store } = await renderLayers(["c"]);
      fireEvent.click(getLayersBody());
      await waitFor(() => expect(selectedIn(store, key)).toEqual([]));
    });

    it("should clear the selection and open the canvas menu on a right-click", async () => {
      const { key, store } = await renderLayers(["a"]);
      await waitFor(() => expect(isOpen("g")).toBe(true));
      await openMenu(getLayersBody());
      expect(selectedIn(store, key)).toEqual([]);
      expect(readMenuLabels().slice(0, 2)).toEqual([
        ["Expand all", "Collapse all"],
        ["Paste", "Select all"],
      ]);
      clickMenuItem("Expand all");
      await waitFor(() => expect(isOpen(LINES)).toBe(true));
      await openMenu(getLayersBody());
      expect(readMenuLabels()[0]).toEqual(["Collapse all"]);
    });
  });

  describe("open state", () => {
    it("should fold into its button and keep the state in the session", async () => {
      const { key, store } = await renderLayers();
      fireEvent.click(screen.getByRole("button", { name: "Hide layers" }));
      // The specs turn motion off, so the fold the island now plays sends no end.
      const island = getLayers();
      expect(withMotion(() => getComputedStyle(island).animationName)).toBe(FOLD);
      fireEvent.animationEnd(island, { animationName: FOLD });
      await waitFor(() => expect(documentOf(store, key)?.layers.hidden).toBe(true));
      expect(queryLayer("g")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Show layers" }));
      await waitFor(() => expect(queryLayer("g")).not.toBeNull());
      expect(documentOf(store, key)?.layers.hidden).toBe(false);
    });

    it("should open and fold with the duration and curve of a dialog", async () => {
      await renderLayers();
      const island = getLayers();
      expect(motionOf(island)).toEqual({ name: UNFOLD, ...dialogMotion() });
      fireEvent.click(screen.getByRole("button", { name: "Hide layers" }));
      expect(motionOf(island)).toEqual({ name: FOLD, ...dialogMotion() });
    });

    it("should keep the width of a resize in the session", async () => {
      const { key, store } = await renderLayers();
      const handle = getLayers().querySelector<HTMLElement>(".lyra-resize__handle");
      if (handle == null) throw new Error("no resize handle");
      const { left, top } = handle.getBoundingClientRect();
      // The resize tracks the pointer on the window, and takes moves on the next frame.
      fireEvent.pointerDown(handle, {
        pointerId: 1,
        button: 0,
        isPrimary: true,
        clientX: left,
        clientY: top,
      });
      fireEvent.pointerMove(window, { pointerId: 1, clientX: left + 60, clientY: top });
      await act(async () => await scheduler.nextFrame());
      fireEvent.pointerUp(window, { pointerId: 1, clientX: left + 60, clientY: top });
      await waitFor(() => expect(documentOf(store, key)?.layers.width).toBe(300));
    });
  });

  describe("fit", () => {
    const canvas = (): HTMLElement => {
      const el = document.querySelector<HTMLElement>(".react-flow");
      if (el == null) throw new Error("no canvas");
      return el;
    };

    // The space between the given x and the symbols, and between the symbols and the
    // right edge of the canvas.
    const gaps = (start: number): { left: number; right: number } => {
      const symbols = Diagram.selectNodesScreenBounds(canvas());
      if (symbols == null) throw new Error("no symbols");
      return {
        left: box.left(symbols) - start,
        right: canvas().getBoundingClientRect().right - box.right(symbols),
      };
    };

    const expectCentered = (start: () => number): Promise<void> =>
      waitFor(() => {
        const gap = gaps(start());
        expect(gap.left).toBeGreaterThan(0);
        expect(Math.abs(gap.left - gap.right)).toBeLessThanOrEqual(2);
      });

    const canvasLeft = (): number => canvas().getBoundingClientRect().left;
    const panelRight = (): number => getLayers().getBoundingClientRect().right;

    const renderClosed = () =>
      renderSchematic(InHaul, {
        schematic: { nodes: NODES, edges: EDGES },
        sessionState: { editable: true, layers: { hidden: true, width: 240 } },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });

    it("should center the symbols beside the open panel", async () => {
      await renderLayers();
      await expectCentered(panelRight);
    });

    it("should center the symbols in the whole canvas while the panel is closed", async () => {
      await renderClosed();
      await expectCentered(canvasLeft);
    });

    it.each([
      {
        fit: "the fit button",
        run: () =>
          fireEvent.click(screen.getByRole("button", { name: "Fit view to contents" })),
      },
      {
        fit: "Zoom to fit",
        run: async () => {
          fireEvent.click(screen.getByRole("button", { name: "Zoom" }));
          fireEvent.click(
            await screen.findByRole("menuitem", { name: /^Zoom to fit/, hidden: true }),
          );
        },
      },
      {
        fit: "a Control-click of empty canvas",
        run: () => fireEvent.pointerDown(getPane(), { button: 0, ctrlKey: true }),
      },
    ])(
      "should center the symbols beside the panel on $fit after it opens",
      async ({ run }) => {
        await renderClosed();
        await expectCentered(canvasLeft);
        fireEvent.click(screen.getByRole("button", { name: "Show layers" }));
        await waitFor(() => getLayer("g"));
        await run();
        await expectCentered(panelRight);
      },
    );

    it("should center the symbols in the whole canvas outside edit mode", async () => {
      await renderSchematic(InHaul, {
        schematic: { nodes: NODES, edges: EDGES },
        sessionState: { editable: false },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await expectCentered(canvasLeft);
    });
  });

  // A panel that re-renders on each drag frame redraws every thumbnail on each frame.
  it("should not re-render when a symbol moves", async () => {
    const { Counted, counts, reset } = createRenderCounter();
    const Bench = (): ReactElement => (
      <HaulProvider>
        <SchematicBench>
          <Counted id="layers">
            <Layers.Panel />
          </Counted>
        </SchematicBench>
      </HaulProvider>
    );
    const { key } = await renderSchematic(Bench, {
      schematic: { nodes: NODES, edges: EDGES },
      sessionState: { editable: true },
      additionalRegistry: STUB_REGISTRY,
      visible: true,
    });
    await waitFor(() => getLayer("g"));
    reset();
    await act(async () => {
      await client.schematics.dispatch(
        key,
        schematic.setNodePosition({ key: "c", position: { x: 480, y: 40 } }),
      );
    });
    await waitFor(() => expect(getElement("c").style.transform).toContain("480px"));
    expect(counts.get("layers")).toBeUndefined();
  });
});
