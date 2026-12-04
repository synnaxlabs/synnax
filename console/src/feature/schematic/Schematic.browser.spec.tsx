// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  framer,
  panel,
  project,
  schematic,
} from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { Panel as PPanel, Schematic as PSchematic } from "@synnaxlabs/pluto";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import { location, type xy } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { z } from "zod";

import { Channel } from "@/feature/channel";
import { Schematic } from "@/feature/schematic";
import { ArrangeKeys } from "@/feature/schematic/ArrangeKeys";
import {
  client,
  createSymbolPayload,
  createValveNode,
  getCanvas,
  getElement,
  getPane,
  isControlPinned,
  preloadTab,
  readMenu,
  readMenuLabels,
  renderSchematic,
  retrieveConfigs,
  TabToolbar,
  testProjectKey,
} from "@/feature/schematic/testutil";
import { Nav } from "@/platform/nav";
import { createResource } from "@/platform/tree/testutil";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  createTestClientWithGrants,
  type Grants,
  HaulProvider,
  installMissingGPU,
} from "@/testutil";

const stateZ = z.looseObject({});

// The real diagram worker needs a canvas, and the published ether entry does not export
// the control workers.
class DiagramStub extends aether.Composite<typeof stateZ> {
  static readonly TYPE = "Diagram";
  override schema = stateZ;
}

class ControllerStub extends aether.Composite<typeof stateZ> {
  static readonly TYPE = "Controller";
  override schema = stateZ;
}

class LegendStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "Legend";
  override schema = stateZ;
}

// Symbols draw through workers that the published ether entry does not export.
class SymbolNodeStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "SymbolNode";
  override schema = stateZ;
}

class ValueStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "value";
  override schema = stateZ;
}

class StringValueStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "StringValue";
  override schema = stateZ;
}

const REGISTRY = {
  [DiagramStub.TYPE]: DiagramStub,
  [ControllerStub.TYPE]: ControllerStub,
  [LegendStub.TYPE]: LegendStub,
  [SymbolNodeStub.TYPE]: SymbolNodeStub,
  [ValueStub.TYPE]: ValueStub,
  [StringValueStub.TYPE]: StringValueStub,
};

const EDIT: Grants = {
  retrieve: [
    panel.TYPE_RESOURCE_ID,
    project.TYPE_RESOURCE_ID,
    schematic.TYPE_RESOURCE_ID,
  ],
  update: [schematic.TYPE_RESOURCE_ID],
};

const { Content } = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];

const openMenu = async (grants: Grants): Promise<void> => {
  await renderSchematic(Content, {
    as: await createTestClientWithGrants(client, grants),
    additionalRegistry: REGISTRY,
    sessionState: { editable: false },
    visible: true,
  });
  fireEvent.contextMenu(await screen.findByText("No symbols in this schematic"));
  // Both items resolve a permission query, so the edit item proves the menu settled.
  await screen.findByText("Enable editing");
};

preloadTab();

describe("Schematic tab content", () => {
  describe("when the canvas has no GPU", () => {
    installMissingGPU();

    it("shows a placeholder in place of the schematic", async () => {
      const InCanvas = () => (
        <Vis.Canvas>
          <Content />
        </Vis.Canvas>
      );
      await renderSchematic(InCanvas, { additionalRegistry: canvas.REGISTRY });
      expect(await screen.findByText("GPU required")).toBeDefined();
      expect(
        screen.getByText(
          "Schematics need a GPU to render. Run the Console on a machine with a GPU.",
        ),
      ).toBeDefined();
    });
  });

  describe("control menu", () => {
    it("should offer control to a user who can command", async () => {
      await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] });
      expect(await screen.findByText("Take control")).toBeTruthy();
    });

    it("should not offer control to a user who cannot command", async () => {
      await openMenu(EDIT);
      expect(screen.queryByText("Take control")).toBeNull();
    });
  });

  describe("context menu", () => {
    const tank = (
      key: string,
      x: number,
      input: Partial<PSchematic.Node.Input<"tank">> = {},
    ): schematic.Node =>
      schematic.nodeZ.parse({
        key,
        position: { x, y: 0 },
        config: PSchematic.Node.createConfig({ variant: "tank", ...input }),
      });

    const pipe = (key: string, from: string, to: string): schematic.Edge =>
      schematic.edgeZ.parse({
        key,
        source: { node: from, param: "1" },
        target: { node: to, param: "2" },
        config: { variant: "pipe" },
      });

    const NODES = [tank("a", 0), tank("b", 200), tank("c", 400)];
    const EDGES = [pipe("ab", "a", "b"), pipe("bc", "b", "c")];
    const MODES = ["Disable editing", "Take control"];
    const ORDER = ["Bring to front", "Bring forward", "Send backward", "Send to back"];

    const renderMenu = async (
      selected: string[],
      { nodes = NODES, edges = EDGES, editable = true } = {},
    ) => {
      const rendered = await renderSchematic(Content, {
        schematic: { nodes, edges },
        sessionState: { editable, selected },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement(nodes[0].key));
      return rendered;
    };

    const open = async (target: HTMLElement): Promise<void> => {
      fireEvent.contextMenu(target);
      // The mode items resolve a permission query, so they prove the menu settled.
      await screen.findByRole("menuitem", { name: /able editing/, hidden: true });
    };

    it("should act on one symbol", async () => {
      await renderMenu(["a"]);
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste", "Duplicate"],
        ["Arrange", "Lock", "Change symbol", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Rotate right", "Rotate left"],
        ORDER,
      ]);
    });

    it("should flip one symbol that draws mirrored", async () => {
      const valve = schematic.nodeZ.parse({
        key: "v",
        position: { x: 0, y: 0 },
        config: createValveNode(),
      });
      const { key } = await renderMenu(["v"], { nodes: [valve], edges: [] });
      await open(getElement("v"));
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Rotate right", "Rotate left", "Flip horizontal", "Flip vertical"],
        ORDER,
      ]);
      fireEvent.click(
        screen.getByRole("menuitem", { name: /Flip horizontal/, hidden: true }),
      );
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).v).toMatchObject({ mirrored: true }),
      );
    });

    it("should offer Copy, Unlock, and the symbol items on a locked symbol", async () => {
      await renderMenu(["a"], { nodes: [{ ...NODES[0], locked: true }], edges: [] });
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([["Copy"], ["Unlock", "Change symbol"], MODES]);
    });

    const createValue = async (label: string) => {
      const ch = await client.channels.create({
        name: uniqueName("pressure"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const node = schematic.nodeZ.parse({
        key: "v",
        position: { x: 0, y: 0 },
        config: PSchematic.Node.createConfig({
          variant: "value",
          channel: ch.key,
          label: { label },
        }),
      });
      return { ch, node };
    };

    // The item shows once the data types of the symbol's channels load.
    const findOpenLinePlot = async (): Promise<HTMLElement> =>
      await screen.findByRole("menuitem", { name: "Open line plot", hidden: true });

    it("should lead with Open line plot for a symbol that reads a channel", async () => {
      const label = uniqueName("Pressure");
      const { ch, node } = await createValue(label);
      const { store } = await renderMenu(["v"], { nodes: [node], edges: [] });
      store.dispatch(Session.Project.select(await testProjectKey()));
      await open(getElement("v"));
      const item = await findOpenLinePlot();
      expect(readMenuLabels()[0]).toEqual(["Open line plot"]);
      fireEvent.click(item);
      await waitFor(async () => {
        const [plot] = await client.lineplots.retrieve({ searchTerm: label });
        expect(plot?.name).toBe(label);
        expect(plot?.channels.y1).toEqual([ch.key]);
      });
    });

    it("should leave out Open line plot for a symbol that reads no numeric channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("status"),
        dataType: DataType.STRING,
        virtual: true,
      });
      const node = schematic.nodeZ.parse({
        key: "s",
        position: { x: 0, y: 0 },
        config: PSchematic.Node.createConfig({
          variant: "string_display",
          channel: ch.key,
        }),
      });
      await renderMenu(["s"], { nodes: [node], edges: [] });
      await open(getElement("s"));
      expect(readMenuLabels()[0]).toEqual(["Cut", "Copy", "Paste", "Duplicate"]);
    });

    it("should change and edit a custom symbol", async () => {
      const symbol = await client.schematics.symbols.create(
        createSymbolPayload(uniqueName("custom")),
      );
      const { key, store } = await renderMenu(["v"], {
        nodes: [
          schematic.nodeZ.parse({
            key: "v",
            position: { x: 0, y: 0 },
            config: createValveNode({ spec: { type: "custom", key: symbol.key } }),
          }),
        ],
        edges: [],
      });
      await open(getElement("v"));
      expect(readMenuLabels()[1]).toEqual([
        "Arrange",
        "Lock",
        "Change symbol",
        "Edit symbol",
        "Select connected",
        "Select same kind",
      ]);
      fireEvent.click(
        screen.getByRole("menuitem", { name: "Change symbol", hidden: true }),
      );
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.toolbar,
        ).toMatchObject({ selectedTab: "symbols", changing: true }),
      );
      await open(getElement("v"));
      fireEvent.click(
        screen.getByRole("menuitem", { name: "Edit symbol", hidden: true }),
      );
      expect(await screen.findByDisplayValue(symbol.name)).toBeDefined();
    });

    it("should act on several symbols", async () => {
      await renderMenu(["a", "b"]);
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste", "Duplicate"],
        ["Arrange", "Group", "Lock", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Align"],
        ["Rotate right", "Rotate left"],
        ORDER,
      ]);
    });

    it("should give a selection of symbols and lines the menu of several symbols", async () => {
      await renderMenu(["a", "ab"]);
      await open(getElement("a"));
      expect(readMenuLabels()[1]).toEqual([
        "Arrange",
        "Lock",
        "Select connected",
        "Select same kind",
      ]);
    });

    it("should act on a group", async () => {
      const box = schematic.nodeZ.parse({
        key: "g",
        position: { x: 0, y: 0 },
        config: PSchematic.Node.createConfig({ variant: "group_box" }),
      });
      await renderMenu(["g", "a", "b"], {
        nodes: [box, { ...NODES[0], parent: "g" }, { ...NODES[1], parent: "g" }],
        edges: [],
      });
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste", "Duplicate"],
        ["Arrange", "Ungroup", "Lock"],
        ["Delete"],
        MODES,
      ]);
    });

    it("should offer Ungroup for a selection of two groups", async () => {
      const box = (key: string): schematic.Node =>
        schematic.nodeZ.parse({
          key,
          position: { x: 0, y: 0 },
          config: PSchematic.Node.createConfig({ variant: "group_box" }),
        });
      await renderMenu(["g", "a", "b", "h", "c"], {
        nodes: [
          box("g"),
          box("h"),
          { ...NODES[0], parent: "g" },
          { ...NODES[1], parent: "g" },
          { ...NODES[2], parent: "h" },
        ],
        edges: [],
      });
      await open(getElement("a"));
      expect(readMenuLabels()[1]).toContain("Ungroup");
    });

    it("should act on one line", async () => {
      const { key } = await renderMenu(["ab"]);
      await waitFor(() => getElement("ab"));
      await open(getElement("ab"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste"],
        ["Arrange", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([ORDER]);
      fireEvent.click(
        screen.getByRole("menuitem", { name: /Bring to front/, hidden: true }),
      );
      await waitFor(async () => {
        const { edges } = await client.schematics.retrieve(key);
        const rank = (k: string) => edges.find((e) => e.key === k)?.zIndex ?? 0;
        expect(rank("ab")).toBeGreaterThan(rank("bc"));
      });
    });

    it("should act on several lines", async () => {
      await renderMenu(["ab", "bc"]);
      await waitFor(() => getElement("ab"));
      await open(getElement("ab"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste"],
        ["Arrange", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
    });

    it("should act on the canvas", async () => {
      await renderMenu([]);
      await open(getPane());
      expect(readMenuLabels()).toEqual([
        ["Paste", "Select all"],
        ["Zoom to fit", "Zoom to 100%"],
        ["Undo", "Redo"],
        MODES,
      ]);
      expect(screen.queryByText("Reload Console")).toBeNull();
    });

    it("should lead every item with an icon", async () => {
      await renderMenu(["a", "b"]);
      await open(getElement("a"));
      expect(
        readMenu()
          .flat()
          .filter(({ icon }) => !icon),
      ).toEqual([]);
    });

    it("should act on the symbol under the pointer in view mode", async () => {
      const { node } = await createValue(uniqueName("Pressure"));
      await renderMenu([], { nodes: [node, NODES[0]], edges: [], editable: false });
      const VIEW_MODES = ["Enable editing", "Take control"];
      await open(getElement("v"));
      await findOpenLinePlot();
      expect(readMenuLabels()).toEqual([["Open line plot"], VIEW_MODES]);
      fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([VIEW_MODES]);
    });

    it("should open the view-mode menu on Shift+F10 in the canvas", async () => {
      await renderMenu([], { editable: false });
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), { code: "ShiftLeft", shiftKey: true });
        fireEvent.keyDown(getCanvas(), { code: "F10", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { code: "F10", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { code: "ShiftLeft" });
      });
      await screen.findByRole("menuitem", { name: /Enable editing/, hidden: true });
      expect(readMenuLabels()).toEqual([
        ["Zoom to fit"],
        ["Enable editing", "Take control"],
      ]);
    });

    it("should open the view-mode menu on the Menu key in the canvas", async () => {
      await renderMenu([], { editable: false });
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), { code: "ContextMenu" });
        fireEvent.keyUp(getCanvas(), { code: "ContextMenu" });
      });
      await screen.findByRole("menuitem", { name: /Enable editing/, hidden: true });
      expect(readMenuLabels()).toEqual([
        ["Zoom to fit"],
        ["Enable editing", "Take control"],
      ]);
    });
  });

  describe("canvas controls", () => {
    const TANK = schematic.nodeZ.parse({
      key: "a",
      position: { x: 0, y: 0 },
      config: PSchematic.Node.createConfig({ variant: "tank" }),
    });

    // Returns a function that reads the stored snap state of the schematic.
    const renderControls = async (editable: boolean) => {
      const { key, store } = await renderSchematic(Content, {
        schematic: { nodes: [TANK] },
        sessionState: { editable },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      // The zoom control shows in both modes, so it proves the controls rendered.
      await screen.findByRole("button", { name: "Zoom" });
      return () =>
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.snap;
    };

    it("should leave the snap controls out of view mode", async () => {
      await renderControls(false);
      expect(screen.queryByRole("button", { name: "Snap" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Snap mode" })).toBeNull();
    });

    it("should save a snap mode pick and a snap toggle to the schematic", async () => {
      const snapOf = await renderControls(true);
      expect(snapOf()).toEqual({ disabled: false, mode: "partner" });
      fireEvent.click(screen.getByRole("button", { name: "Snap mode" }));
      fireEvent.click(await screen.findByText("Box"));
      await waitFor(() => expect(snapOf()).toEqual({ disabled: false, mode: "box" }));
      fireEvent.click(screen.getByRole("button", { name: "Snap" }));
      await waitFor(() => expect(snapOf()).toEqual({ disabled: true, mode: "box" }));
    });

    it.each(["Snap mode", "Zoom"])(
      "should keep the %s control shown while its menu is open",
      async (name) => {
        await renderControls(true);
        const control = screen.getByRole("button", { name });
        expect(isControlPinned(control)).toBe(false);
        fireEvent.click(control);
        await waitFor(() => expect(isControlPinned(control)).toBe(true));
        fireEvent.click(control);
        await waitFor(() => expect(isControlPinned(control)).toBe(false));
      },
    );

    it("should stop keeping the snap toggle shown when its key turns snapping off", async () => {
      const snapOf = await renderControls(true);
      const toggle = screen.getByRole("button", { name: "Snap" });
      fireEvent.click(screen.getByRole("button", { name: "Snap mode" }));
      await waitFor(() => expect(isControlPinned(toggle)).toBe(true));
      await act(async () => {
        fireEvent.keyDown(document.body, { code: "ControlLeft", ctrlKey: true });
        fireEvent.keyDown(document.body, { code: "Quote", ctrlKey: true });
        fireEvent.keyUp(document.body, { code: "Quote", ctrlKey: true });
        fireEvent.keyUp(document.body, { code: "ControlLeft" });
      });
      await waitFor(() => expect(snapOf()?.disabled).toBe(true));
      expect(isControlPinned(toggle)).toBe(false);
    });
  });

  describe("arrange keys", () => {
    // The nav bar binds R to the Ranges toolbar, outside any area.
    const RANGES: Nav.Toolbar = {
      key: "ranges",
      content: <div />,
      icon: <Icon.Range />,
      tooltip: "Ranges",
      name: "ranges",
      keys: ["R"],
    };
    const NAV_BINDINGS = { [Nav.toggleCommand(RANGES)]: RANGES.keys };

    const Bench = ({ onToggle }: { onToggle: () => void }): ReactElement => (
      <>
        <Nav.Menu
          items={RANGES}
          onSelect={() => {}}
          onStartHover={() => {}}
          onStopHover={() => {}}
          onToggle={onToggle}
          onPin={() => {}}
        />
        <Content />
      </>
    );

    const TANK = PSchematic.Node.createConfig({ variant: "tank" });

    const pressR = async (target: Element): Promise<void> =>
      await act(async () => {
        fireEvent.keyDown(target, { code: "KeyR" });
        fireEvent.keyUp(target, { code: "KeyR" });
      });

    it("should rotate the selection on R while the canvas has the focus", async () => {
      const onToggle = vi.fn();
      const { key } = await renderSchematic(() => <Bench onToggle={onToggle} />, {
        bindings: NAV_BINDINGS,
        schematic: {
          nodes: [
            {
              key: "a",
              position: { x: 0, y: 0 },
              config: TANK,
            },
          ],
        },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      getCanvas().focus();
      await pressR(getCanvas());
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).a).toMatchObject({
          orientation: location.rotate(TANK.orientation, "clockwise"),
        }),
      );
      expect(onToggle).not.toHaveBeenCalled();
    });

    it("should open the Ranges toolbar on R outside the canvas", async () => {
      const onToggle = vi.fn();
      const { key } = await renderSchematic(() => <Bench onToggle={onToggle} />, {
        bindings: NAV_BINDINGS,
        schematic: {
          nodes: [
            {
              key: "a",
              position: { x: 0, y: 0 },
              config: TANK,
            },
          ],
        },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      await pressR(document.body);
      expect(onToggle).toHaveBeenCalledOnce();
      expect((await retrieveConfigs(key)).a).toMatchObject({
        orientation: TANK.orientation,
      });
    });

    it("should align the selection left on Alt+A while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "a", position: { x: 0, y: 0 }, config: TANK },
            { key: "b", position: { x: 200, y: 300 }, config: TANK },
          ],
        },
        sessionState: { editable: true, selected: ["a", "b"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("b"));
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), { code: "AltLeft", altKey: true });
        fireEvent.keyDown(getCanvas(), { code: "KeyA", altKey: true });
        fireEvent.keyUp(getCanvas(), { code: "KeyA", altKey: true });
        fireEvent.keyUp(getCanvas(), { code: "AltLeft" });
      });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.map((n) => n.position.x)).toEqual([0, 0]);
      });
    });

    it("should align the selection left from the palette outside the canvas", async () => {
      let context: Shortcut.ContextValue | undefined;
      const Bench = (): ReactElement => {
        context = Shortcut.useContext();
        return <Content />;
      };
      const { key } = await renderSchematic(Bench, {
        schematic: {
          nodes: [
            { key: "a", position: { x: 0, y: 0 }, config: TANK },
            { key: "b", position: { x: 200, y: 300 }, config: TANK },
          ],
        },
        sessionState: { editable: true, selected: ["a", "b"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("b"));
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      const command = Schematic.ARRANGE_COMMANDS.alignLeft.key;
      expect(context?.available(command)).toBe(true);
      await act(async () => {
        expect(context?.run(command)).toBe(true);
      });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.map((n) => n.position.x)).toEqual([0, 0]);
      });
    });

    it("should rotate the selection left on Shift+R while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), { code: "ShiftLeft", shiftKey: true });
        fireEvent.keyDown(getCanvas(), { code: "KeyR", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { code: "KeyR", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { code: "ShiftLeft" });
      });
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).a).toMatchObject({
          orientation: location.rotate(TANK.orientation, "counterclockwise"),
        }),
      );
    });

    it.each([
      { trigger: "Alt+Shift+H", code: "KeyH", axis: "x" },
      { trigger: "Alt+Shift+V", code: "KeyV", axis: "y" },
    ] as const)(
      "should space the selection evenly along $axis on $trigger",
      async ({ code, axis }) => {
        const at = (offset: number): xy.XY => ({ x: 0, y: 0, [axis]: offset });
        const { key } = await renderSchematic(Content, {
          schematic: {
            nodes: [
              { key: "a", position: at(0), config: TANK },
              { key: "b", position: at(100), config: TANK },
              { key: "c", position: at(400), config: TANK },
            ],
          },
          sessionState: { editable: true, selected: ["a", "b", "c"] },
          additionalRegistry: REGISTRY,
          visible: true,
        });
        await waitFor(() => getElement("c"));
        getCanvas().focus();
        await act(async () => {
          const held = { altKey: true, shiftKey: true };
          fireEvent.keyDown(getCanvas(), { code: "AltLeft", altKey: true });
          fireEvent.keyDown(getCanvas(), { code: "ShiftLeft", ...held });
          fireEvent.keyDown(getCanvas(), { code, ...held });
          fireEvent.keyUp(getCanvas(), { code, ...held });
          fireEvent.keyUp(getCanvas(), { code: "ShiftLeft", altKey: true });
          fireEvent.keyUp(getCanvas(), { code: "AltLeft" });
        });
        await waitFor(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          const position = (k: string) => nodes.find((n) => n.key === k)?.position;
          expect([position("a"), position("b"), position("c")]).toEqual([
            at(0),
            at(200),
            at(400),
          ]);
        });
      },
    );

    // Holds each modifier, then presses and lets go of the key with the modifiers held.
    const pressWith = async (code: string, modifiers: string[] = []): Promise<void> =>
      await act(async () => {
        const held = {
          altKey: modifiers.includes("Alt"),
          shiftKey: modifiers.includes("Shift"),
        };
        for (const m of modifiers)
          fireEvent.keyDown(getCanvas(), { code: `${m}Left`, ...held });
        fireEvent.keyDown(getCanvas(), { code, ...held });
        fireEvent.keyUp(getCanvas(), { code, ...held });
        for (const m of [...modifiers].reverse())
          fireEvent.keyUp(getCanvas(), { code: `${m}Left` });
      });

    it("should flip the selection on Shift+H while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [{ key: "v", position: { x: 0, y: 0 }, config: createValveNode() }],
        },
        sessionState: { editable: true, selected: ["v"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("v"));
      getCanvas().focus();
      await pressWith("KeyH", ["Shift"]);
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).v).toMatchObject({ mirrored: true }),
      );
    });

    it("should space the selection on Alt+Shift+H without a flip", async () => {
      const at = (x: number) => ({ x, y: 0 });
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "a", position: at(0), config: createValveNode() },
            { key: "b", position: at(100), config: createValveNode() },
            { key: "c", position: at(400), config: createValveNode() },
          ],
        },
        sessionState: { editable: true, selected: ["a", "b", "c"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("c"));
      getCanvas().focus();
      await pressWith("KeyH", ["Alt", "Shift"]);
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.find((n) => n.key === "b")?.position).toEqual(at(200));
      });
      const configs = await retrieveConfigs(key);
      expect(["a", "b", "c"].map((k) => configs[k])).toEqual(
        ["a", "b", "c"].map(() => expect.objectContaining({ mirrored: false })),
      );
    });

    it.each([
      { trigger: "]", code: "BracketRight", modifiers: [], selected: "a" },
      { trigger: "[", code: "BracketLeft", modifiers: [], selected: "b" },
      { trigger: "Alt+]", code: "BracketRight", modifiers: ["Alt"], selected: "a" },
      { trigger: "Alt+[", code: "BracketLeft", modifiers: ["Alt"], selected: "b" },
    ])(
      "should move the selection in the order on $trigger",
      async ({ trigger, code, modifiers, selected }) => {
        // a and b overlap, so a one-step move passes the other, over the lines.
        const { key } = await renderSchematic(Content, {
          schematic: {
            nodes: [
              { key: "a", position: { x: 0, y: 0 }, config: createValveNode() },
              { key: "b", position: { x: 10, y: 0 }, config: createValveNode() },
            ],
          },
          sessionState: { editable: true, selected: [selected] },
          additionalRegistry: REGISTRY,
          visible: true,
        });
        // React Flow shows a symbol once it measures it, and a step reads that size.
        await waitFor(() =>
          ["a", "b"].forEach((k) =>
            expect(getElement(k).style.visibility).toBe("visible"),
          ),
        );
        getCanvas().focus();
        await pressWith(code, modifiers);
        await waitFor(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          const z = (k: string) => nodes.find((n) => n.key === k)?.zIndex ?? 0;
          expect(z("a")).toBeGreaterThan(z("b"));
          // Send to back puts the symbol under the lines, and a step does not.
          if (trigger === "[") expect(z("b")).toBeLessThanOrEqual(-2);
          else expect(z("b")).toBeGreaterThanOrEqual(0);
        });
      },
    );

    it("should rotate the selection as it is when R fires", async () => {
      const { key, store } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "a", position: { x: 0, y: 0 }, config: TANK },
            { key: "b", position: { x: 200, y: 0 }, config: TANK },
          ],
        },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("b"));
      act(() => {
        store.dispatch(Session.Schematic.setSelected({ key, selected: ["b"] }));
      });
      getCanvas().focus();
      await pressR(getCanvas());
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).b).toMatchObject({
          orientation: location.rotate(TANK.orientation, "clockwise"),
        }),
      );
      expect((await retrieveConfigs(key)).a).toMatchObject({
        orientation: TANK.orientation,
      });
    });

    // The keys hold a key listener, so a hook that re-renders on each drag frame
    // would drop and add that listener on each frame.
    it("should not re-render the arrange keys when a symbol moves", async () => {
      const { Counted, counts, reset } = createRenderCounter();
      // The keys mount inside the canvas, since an order change and a flip read where
      // the symbols draw.
      const Bench = (): ReactElement => {
        const { key } = PPanel.useTabResource();
        return (
          <PSchematic.Suspended schematicKey={key}>
            <PSchematic.Schematic
              editable
              visible
              viewport={{ position: { x: 0, y: 0 }, zoom: 1 }}
              onViewportChange={() => {}}
              onEditableChange={() => {}}
              fitViewOnResize={false}
              setFitViewOnResize={() => {}}
              viewportMode="select"
              onViewportModeChange={() => {}}
            >
              <Counted id="keys">
                <ArrangeKeys />
              </Counted>
            </PSchematic.Schematic>
          </PSchematic.Suspended>
        );
      };
      const { key } = await renderSchematic(Bench, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      reset();
      await act(async () => {
        await client.schematics.dispatch(
          key,
          schematic.setNodePosition({ key: "a", position: { x: 80, y: 40 } }),
        );
      });
      await waitFor(() => expect(getElement("a").style.transform).toContain("80px"));
      expect(counts.get("keys")).toBeUndefined();
    });
  });

  describe("place from the symbols tab", () => {
    const WithSymbols = (): ReactElement => (
      <>
        <Content />
        <TabToolbar />
      </>
    );

    it("should give the canvas the focus, so Control+D copies the placed symbol", async () => {
      const tank = PSchematic.Node.createConfig({ variant: "tank" });
      const { key } = await renderSchematic(WithSymbols, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: tank }] },
        sessionState: {
          editable: true,
          toolbar: {
            selectedTab: "symbols",
            selectedSymbolGroup: "general",
            changing: false,
          },
        },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      const symbols = await waitFor(() => {
        const el = document.querySelector<HTMLElement>(".console-schematic__symbols");
        assertDefined(el);
        return el;
      });
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      fireEvent.click(await within(symbols).findByText("Box", { selector: "small" }));
      await waitFor(async () =>
        expect((await client.schematics.retrieve(key)).nodes).toHaveLength(2),
      );
      await waitFor(() =>
        expect(getCanvas().contains(document.activeElement)).toBe(true),
      );
      await act(async () => {
        const target = document.activeElement ?? document.body;
        fireEvent.keyDown(target, { code: "ControlLeft", ctrlKey: true });
        fireEvent.keyDown(target, { code: "KeyD", ctrlKey: true });
        fireEvent.keyUp(target, { code: "KeyD", ctrlKey: true });
        fireEvent.keyUp(target, { code: "ControlLeft" });
      });
      await waitFor(async () =>
        expect((await client.schematics.retrieve(key)).nodes).toHaveLength(3),
      );
    });
  });

  describe("drop from the channel tree", () => {
    interface SourceProps {
      items: Haul.Item[];
    }

    const Source = ({ items }: SourceProps): ReactElement => {
      const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
      return (
        <div
          draggable
          aria-label="Channel"
          onDragStart={(event) => startDrag({ event, items, preview: null })}
          onDragEnd={onDragEnd}
        />
      );
    };

    it("should make a text display for a built-in JSON channel", async () => {
      const builtIns = await client.channels.retrieve({ builtIn: true });
      const ch = builtIns.find((c) => c.dataType.equals(DataType.JSON));
      assertDefined(ch, "the Core has no built-in JSON channel");
      const items = Channel.TREE_ITEMS.channel.haulItems(
        createResource(channel.resourceID(ch.key), ch.name),
        client,
      );
      const WithTree = (): ReactElement => (
        <HaulProvider>
          <Content />
          <Source items={items} />
        </HaulProvider>
      );
      const { key } = await renderSchematic(WithTree, {
        sessionState: { editable: true },
        additionalRegistry: REGISTRY,
        visible: true,
      });
      const pane = await waitFor(getPane);
      const { left, top, width, height } = pane.getBoundingClientRect();
      const dataTransfer = new DataTransfer();
      const pointer = {
        clientX: left + width / 2,
        clientY: top + height / 2,
        dataTransfer,
      };
      await act(async () => {
        fireEvent.dragStart(screen.getByLabelText("Channel"), { dataTransfer });
        fireEvent.dragOver(pane, pointer);
        fireEvent.drop(pane, pointer);
      });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes).toHaveLength(1);
        expect(nodes[0].config).toMatchObject({
          variant: "string_display",
          channel: ch.key,
        });
      });
    });
  });
});
