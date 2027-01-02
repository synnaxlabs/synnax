// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  type color as clientColor,
  DataType,
  framer,
  panel,
  project,
  schematic,
  type text,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { Diagram, Schematic as PSchematic } from "@synnaxlabs/pluto";
import { aether, canvas } from "@synnaxlabs/pluto/ether";
import {
  box,
  color,
  location,
  type runtime,
  sleep,
  TimeSpan,
  uuid,
  type xy,
} from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Channel } from "@/feature/channel";
import { Schematic } from "@/feature/schematic";
import { EditCommands } from "@/feature/schematic/EditCommands";
import {
  client,
  createSymbolPayload,
  createValveNode,
  getCanvas,
  getElement,
  getPane,
  isControlPinned,
  mountCanvasText,
  pickSymbol,
  preloadTab,
  renderSchematic,
  retrieveConfigs,
  SchematicBench,
  STUB_REGISTRY,
  TabToolbar,
  testProjectKey,
} from "@/feature/schematic/testutil";
import { getHexInput } from "@/platform/multiedit/testutil";
import { Nav } from "@/platform/nav";
import { createResource } from "@/platform/tree/testutil";
import { Vis } from "@/platform/vis";
import { createControlRegistry } from "@/platform/vis/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  CaptureStatuses,
  createTestClientWithGrants,
  dragHandle,
  getIconButton,
  type Grants,
  HaulProvider,
  installMissingGPU,
  readMenu,
  readMenuLabels,
} from "@/testutil";

const EDIT: Grants = {
  retrieve: [
    panel.TYPE_RESOURCE_ID,
    project.TYPE_RESOURCE_ID,
    schematic.TYPE_RESOURCE_ID,
  ],
  update: [schematic.TYPE_RESOURCE_ID],
};

const { Content } = Schematic.TABS[schematic.TYPE_RESOURCE_ID.type];

const heldStatesZ = z.looseObject({ states: z.unknown().array().default([]) });

const openMenu = async (
  grants: Grants,
  ...commandChannels: number[]
): Promise<void> => {
  await renderSchematic(Content, {
    as: await createTestClientWithGrants(client, grants),
    additionalRegistry: {
      ...STUB_REGISTRY,
      ...createControlRegistry(...commandChannels),
    },
    sessionState: { editable: false },
    visible: true,
  });
  fireEvent.contextMenu(await screen.findByText("No symbols in this schematic"));
  // Both items resolve a permission query, so the edit item proves the menu settled.
  await screen.findByText("Enable editing");
};

const positionsOf = async (key: string): Promise<Record<string, xy.XY>> =>
  Object.fromEntries(
    (await client.schematics.retrieve(key)).nodes.map((n) => [n.key, n.position]),
  );

// React Flow shows a symbol once it measures it, and a step or a hit test reads that
// size.
const waitForMeasured = async (...keys: string[]): Promise<void> =>
  await waitFor(() =>
    keys.forEach((k) => expect(getElement(k).style.visibility).toBe("visible")),
  );

// React Flow adds the element of a line before the line is laid out. Until then, it
// draws nothing, and an edit of its path leaves it as it is.
const waitForDrawn = async (...keys: string[]): Promise<void> =>
  await waitFor(() =>
    keys.forEach((k) => expect(getElement(k).querySelector("path")).not.toBeNull()),
  );

await preloadTab();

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
      await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] }, 1);
      expect(await screen.findByText("Take control")).toBeTruthy();
    });

    it("should not offer control to a user who cannot command", async () => {
      await openMenu(EDIT, 1);
      expect(screen.queryByText("Take control")).toBeNull();
    });

    it("should not offer control of a schematic that sends no command", async () => {
      await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] });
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
      {
        nodes = NODES,
        edges = EDGES,
        editable = true,
        os,
        as,
      }: {
        nodes?: schematic.Node[];
        edges?: schematic.Edge[];
        editable?: boolean;
        os?: runtime.OS;
        as?: typeof client;
      } = {},
    ) => {
      const rendered = await renderSchematic(Content, {
        as,
        schematic: { nodes, edges },
        sessionState: { editable, selected },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
        os,
      });
      // A node stays hidden until React Flow measures it, and some items need its size.
      await waitFor(() =>
        nodes.forEach(({ key }) => expect(getElement(key)).toBeVisible()),
      );
      await waitForDrawn(...edges.map(({ key }) => key));
      return rendered;
    };

    const open = async (target: HTMLElement, at?: xy.XY): Promise<void> => {
      fireEvent.contextMenu(target, at == null ? {} : { clientX: at.x, clientY: at.y });
      // The mode items resolve a permission query, so they prove the menu settled.
      await screen.findByRole("menuitem", { name: /able editing/, hidden: true });
    };

    it("should act on one symbol", async () => {
      await renderMenu(["a"]);
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste", "Duplicate", "Copy properties"],
        ["Arrange", "Lock", "Change symbol", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Straighten lines"],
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

    it("should flip one symbol vertically from the menu", async () => {
      const valve = schematic.nodeZ.parse({
        key: "v",
        position: { x: 0, y: 0 },
        config: createValveNode({ orientation: "left" }),
      });
      const { key } = await renderMenu(["v"], { nodes: [valve], edges: [] });
      await open(getElement("v"));
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /Flip vertical/, hidden: true }),
      );
      // A vertical flip of a symbol that faces left turns it to face right.
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).v).toMatchObject({
          mirrored: true,
          orientation: "right",
        }),
      );
    });

    it("should show the Mac delete glyph on Delete", async () => {
      await renderMenu(["a"], { os: "macOS" });
      await open(getElement("a"));
      const item = screen.getByRole("menuitem", { name: /^Delete/, hidden: true });
      const hint = item.querySelector('[aria-label="shortcut"]');
      expect(hint?.textContent).toBe("⌫");
    });

    it("should offer Copy, Copy properties, Unlock, and the symbol items on a locked symbol", async () => {
      await renderMenu(["a"], { nodes: [{ ...NODES[0], locked: true }], edges: [] });
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([
        ["Copy", "Copy properties"],
        ["Unlock", "Change symbol"],
        MODES,
      ]);
    });

    const createReadout = async (name: string) => {
      const ch = await client.channels.create({
        name: uniqueName("pressure"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const node = schematic.nodeZ.parse({
        key: "v",
        name,
        position: { x: 0, y: 0 },
        config: PSchematic.Node.createConfig({ variant: "readout", channel: ch.key }),
      });
      return { ch, node };
    };

    // The item shows once the data types of the symbol's channels load.
    const findOpenLinePlot = async (): Promise<HTMLElement> =>
      await screen.findByRole("menuitem", { name: "Open line plot", hidden: true });

    it("should lead with Open line plot for a symbol that reads a channel", async () => {
      const label = uniqueName("Pressure");
      const { ch, node } = await createReadout(label);
      const { store } = await renderMenu(["v"], { nodes: [node], edges: [] });
      store.dispatch(Session.Project.select(await testProjectKey()));
      await open(getElement("v"));
      const item = await findOpenLinePlot();
      expect(readMenuLabels()[0]).toEqual(["Open line plot"]);
      fireEvent.click(item);
      await waitFor(async () => {
        const [plot] = await client.linePlots.retrieve({ searchTerm: label });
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
          variant: "readout",
          channel: ch.key,
        }),
      });
      await renderMenu(["s"], { nodes: [node], edges: [] });
      await open(getElement("s"));
      expect(readMenuLabels()[0]).toEqual([
        "Cut",
        "Copy",
        "Paste",
        "Duplicate",
        "Copy properties",
      ]);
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
        ["Align", "Arrange", "Group", "Lock", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Align/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Align"))).toEqual([
        ["Left", "Center", "Right"],
        ["Top", "Middle", "Bottom"],
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Straighten lines"],
        ["Rotate right", "Rotate left"],
        ORDER,
      ]);
    });

    it("should offer Space evenly in Align for three symbols", async () => {
      await renderMenu(["a", "b", "c"]);
      await open(getElement("a"));
      fireEvent.click(screen.getByRole("menuitem", { name: /Align/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Align"))).toEqual([
        ["Left", "Center", "Right"],
        ["Top", "Middle", "Bottom"],
        ["Space evenly across", "Space evenly down"],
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
        ["Arrange", "Ungroup", "Convert to container", "Lock"],
        ["Delete"],
        MODES,
      ]);
    });

    describe("containers", () => {
      const WALL: schematic.Wall = {
        kind: "sealed",
        outline: { type: "builtin", name: "outline_can" },
        dimensions: { width: 300, height: 260 },
      };
      const shape = (x: number): schematic.Node =>
        schematic.nodeZ.parse({
          key: "box",
          name: "Skid",
          position: { x, y: 0 },
          config: PSchematic.Node.createConfig({
            variant: "box",
            dimensions: { width: 600, height: 300 },
          }),
        });

      it("should convert a box to a container that holds the parts inside it", async () => {
        const { key } = await renderMenu(["box"], {
          nodes: [shape(-50), tank("a", 0), tank("far", 900)],
          edges: [],
        });
        await open(getElement("box"));
        expect(readMenuLabels()[1]).toContain("Convert to container");
        clickItem("Convert to container");
        await waitFor(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          const box = nodes.find((n) => n.key === "box");
          expect(box?.name).toBe("Skid");
          expect(box?.config).toMatchObject({
            variant: "group_box",
            wall: {
              kind: "scope",
              outline: { type: "builtin", name: "outline_box" },
              dimensions: { width: 600, height: 300 },
            },
          });
          expect(nodes.find((n) => n.key === "a")?.parent).toBe("box");
          expect(nodes.find((n) => n.key === "far")?.parent).toBeUndefined();
        });
      });

      it("should convert a group to a container of the size it draws at", async () => {
        const group = schematic.nodeZ.parse({
          key: "g",
          position: { x: -20, y: -40 },
          config: PSchematic.Node.createConfig({ variant: "group_box" }),
        });
        const { key } = await renderMenu(["g", "a", "b"], {
          nodes: [group, { ...NODES[0], parent: "g" }, { ...NODES[1], parent: "g" }],
          edges: [],
        });
        await open(getElement("a"));
        clickItem("Convert to container");
        await waitFor(async () => {
          const config = (await retrieveConfigs(key)).g;
          expect(config).toMatchObject({
            variant: "group_box",
            wall: { kind: "scope" },
          });
          if (config.variant !== "group_box") throw new Error("not a group box");
          const { width, height } = config.wall?.dimensions ?? { width: 0, height: 0 };
          expect(width).toBeGreaterThan(200);
          expect(height).toBeGreaterThan(0);
        });
      });

      it("should leave Convert to container out of the menu of a container", async () => {
        const container = schematic.nodeZ.parse({
          key: "c",
          position: { x: -20, y: -40 },
          zIndex: -1,
          config: PSchematic.Node.createConfig({ variant: "group_box", wall: WALL }),
        });
        await renderMenu(["c", "a"], {
          nodes: [container, { ...NODES[0], parent: "c" }],
          edges: [],
        });
        await open(getElement("a"));
        expect(readMenuLabels()[1]).toEqual(["Arrange", "Ungroup", "Lock"]);
      });

      it("should leave Convert to container out of the menu of a symbol", async () => {
        await renderMenu(["a"]);
        await open(getElement("a"));
        expect(readMenuLabels().flat()).not.toContain("Convert to container");
      });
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
      await open(getElement("ab"));
      expect(readMenuLabels()).toEqual([
        ["Cut", "Copy", "Paste", "Copy properties"],
        ["Arrange", "Select connected", "Select same kind"],
        ["Delete"],
        MODES,
      ]);
      fireEvent.click(screen.getByRole("menuitem", { name: /Arrange/, hidden: true }));
      expect(await waitFor(() => readMenuLabels("Arrange"))).toEqual([
        ["Straighten lines"],
        ORDER,
      ]);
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

    const clickItem = (name: string): void => {
      fireEvent.click(screen.getByRole("menuitem", { name, hidden: true }));
    };

    it("should keep the symbol that the menu opened on still when aligning", async () => {
      const { key } = await renderMenu(["a", "b"], {
        nodes: [tank("a", 0), { ...tank("b", 200), position: { x: 200, y: 300 } }],
        edges: [],
      });
      await open(getElement("b"));
      clickItem("Align");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Left", hidden: true }),
      );
      await waitFor(async () => {
        const positions = await positionsOf(key);
        expect([positions.a.x, positions.b]).toEqual([200, { x: 200, y: 300 }]);
      });
    });

    it("should never move a locked symbol when aligning", async () => {
      const { key } = await renderMenu(["a", "b", "c"], {
        nodes: [
          { ...tank("a", 0), locked: true },
          { ...tank("b", 200), position: { x: 200, y: 300 } },
          tank("c", 400),
        ],
        edges: [],
      });
      await open(getElement("c"));
      clickItem("Align");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Left", hidden: true }),
      );
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 400, y: 300 },
          c: { x: 400, y: 0 },
        }),
      );
    });

    it("should align the one free symbol to a locked one from its own menu", async () => {
      const { key } = await renderMenu(["a", "b"], {
        nodes: [
          { ...tank("a", 0), locked: true },
          { ...tank("b", 200), position: { x: 200, y: 300 } },
        ],
        edges: [],
      });
      await open(getElement("b"));
      clickItem("Align");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Left", hidden: true }),
      );
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 0, y: 300 },
        }),
      );
    });

    it("should align to the locked symbol that a right-click points at", async () => {
      const { key } = await renderMenu(["a", "b", "c"], {
        nodes: [
          { ...tank("a", 0), locked: true },
          { ...tank("b", 200), position: { x: 200, y: 300 } },
          { ...tank("c", 400), locked: true },
        ],
        edges: [],
      });
      await waitForMeasured("c");
      // A locked symbol lets the press through to the pane.
      await open(getPane(), box.center(box.construct(getElement("c"))));
      clickItem("Align");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Left", hidden: true }),
      );
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 400, y: 300 },
          c: { x: 400, y: 0 },
        }),
      );
    });

    it("should move a selected symbol so that its line runs straight", async () => {
      const line = schematic.edgeZ.parse({
        key: "ab",
        source: { node: "a", param: "8" },
        target: { node: "b", param: "7" },
        config: { variant: "pipe" },
      });
      const { key } = await renderMenu(["b"], {
        nodes: [tank("a", 0), { ...tank("b", 200), position: { x: 200, y: 12 } }],
        edges: [line],
      });
      await open(getElement("b"));
      clickItem("Arrange");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Straighten lines", hidden: true }),
      );
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 200, y: 0 },
        }),
      );
    });

    it("should say so when there is no line to straighten", async () => {
      const line = schematic.edgeZ.parse({
        key: "ab",
        source: { node: "a", param: "8" },
        target: { node: "b", param: "7" },
        config: { variant: "pipe" },
      });
      const onStatuses = vi.fn();
      const WithStatuses = (): ReactElement => (
        <>
          <Content />
          <CaptureStatuses onStatuses={onStatuses} />
        </>
      );
      const { key } = await renderSchematic(WithStatuses, {
        schematic: { nodes: [tank("a", 0), tank("b", 200)], edges: [line] },
        sessionState: { editable: true, selected: ["b"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitForMeasured("b");
      await waitForDrawn("ab");
      await open(getElement("b"));
      clickItem("Arrange");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Straighten lines", hidden: true }),
      );
      await waitFor(() =>
        expect(onStatuses).toHaveBeenLastCalledWith([
          expect.objectContaining({
            variant: "info",
            message: "No lines to straighten",
          }),
        ]),
      );
      expect(await positionsOf(key)).toEqual({
        a: { x: 0, y: 0 },
        b: { x: 200, y: 0 },
      });
    });

    it("should straighten a line by its free end when the other end is locked", async () => {
      const line = schematic.edgeZ.parse({
        key: "ab",
        source: { node: "a", param: "8" },
        target: { node: "b", param: "7" },
        config: { variant: "pipe" },
      });
      const { key } = await renderMenu(["a", "b"], {
        nodes: [
          tank("a", 0),
          { ...tank("b", 200), position: { x: 200, y: 12 }, locked: true },
        ],
        edges: [line],
      });
      await open(getElement("a"));
      clickItem("Arrange");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Straighten lines", hidden: true }),
      );
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 12 },
          b: { x: 200, y: 12 },
        }),
      );
    });

    it("should take back a straighten of several lines in one undo step", async () => {
      const line = (
        key: string,
        source: string,
        target: string,
        bends: xy.XY[] = [],
      ): schematic.Edge =>
        schematic.edgeZ.parse({
          key,
          source: { node: source, param: "8" },
          target: { node: target, param: "7" },
          config: { variant: "pipe", bends },
        });
      const { key } = await renderMenu(["ab", "bc"], {
        nodes: [
          tank("a", 0),
          { ...tank("b", 200), position: { x: 200, y: 12 } },
          { ...tank("c", 400), position: { x: 400, y: 4 } },
        ],
        edges: [
          line("ab", "a", "b", [
            { x: 150, y: 40 },
            { x: 150, y: 52 },
          ]),
          line("bc", "b", "c"),
        ],
      });
      const read = async () => {
        const { nodes, edges } = await client.schematics.retrieve(key);
        return {
          ys: nodes.map(({ position }) => position.y),
          bends: edges.map(({ config }) => "bends" in config && config.bends),
        };
      };
      const before = await read();
      await open(getElement("ab"));
      clickItem("Arrange");
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Straighten lines", hidden: true }),
      );
      await waitFor(async () => {
        const { ys, bends } = await read();
        expect(new Set(ys).size).toBe(1);
        expect(bends).toEqual([[], []]);
      });
      await open(getPane());
      clickItem("Undo");
      await waitFor(async () => expect(await read()).toEqual(before));
    });

    describe("properties", () => {
      type Store = Awaited<ReturnType<typeof renderSchematic>>["store"];
      const RED: clientColor.Ref = { type: "fixed", value: color.construct("#ff0000") };
      const NODES_WITH_RED = [
        tank("a", 0, { strokeColor: RED }),
        tank("b", 200),
        tank("c", 400),
      ];

      const copyFromA = async (
        key: string,
        store: Store,
        onto: string[] = ["b", "c"],
      ): Promise<void> => {
        await open(getElement("a"));
        clickItem("Copy properties");
        act(() => {
          store.dispatch(Session.Schematic.setSelected({ key, selected: onto }));
        });
      };

      const groupBox = (key: string, locked = false): schematic.Node =>
        schematic.nodeZ.parse({
          key,
          position: { x: 0, y: 200 },
          config: PSchematic.Node.createConfig({ variant: "group_box" }),
          locked,
        });

      const pasteStyle = async (on: string): Promise<void> => {
        await open(getElement(on));
        clickItem("Paste properties");
        fireEvent.click(
          await screen.findByRole("menuitem", { name: "Style", hidden: true }),
        );
      };

      it("should paste the copied style onto every selected symbol", async () => {
        const { key, store } = await renderMenu(["a"], {
          nodes: NODES_WITH_RED,
          edges: [],
        });
        await copyFromA(key, store);
        await open(getElement("b"));
        expect(readMenuLabels()[0]).toEqual([
          "Cut",
          "Copy",
          "Paste",
          "Duplicate",
          "Paste properties",
        ]);
        clickItem("Paste properties");
        expect(await waitFor(() => readMenuLabels("Paste properties"))).toEqual([
          ["All"],
          ["Style", "Label", "Telemetry"],
        ]);
        clickItem("Style");
        await waitFor(async () => {
          const configs = await retrieveConfigs(key);
          expect([configs.b, configs.c]).toMatchObject([
            { strokeColor: RED },
            { strokeColor: RED },
          ]);
        });
      });

      it("should paste the size and weight of a copied style that is deleted", async () => {
        const style = await client.textStyles.create({
          name: uniqueName("style"),
          size: 31,
          weight: 650,
        });
        const textStyle: text.Ref = { type: "named", key: style.key };
        const { key, store } = await renderMenu(["a"], {
          nodes: [tank("a", 0, { label: { textStyle } }), tank("b", 200)],
          edges: [],
        });
        await copyFromA(key, store, ["b"]);
        const { copied } = store.getState()[Session.Schematic.SLICE_NAME];
        expect(copied?.inlines).toMatchObject({
          [style.key]: { type: "fixed", size: 31, weight: 650 },
        });
        await client.textStyles.delete(style.key);
        await open(getElement("b"));
        clickItem("Paste properties");
        fireEvent.click(
          await screen.findByRole("menuitem", { name: "Label", hidden: true }),
        );
        await waitFor(async () => {
          const { b } = await retrieveConfigs(key);
          expect(b).toMatchObject({
            label: { textStyle: { type: "fixed", size: 31, weight: 650 } },
          });
        });
      });

      // A window opened after the delete never held the style.
      it("should paste the size and weight of a copied style that the client does not know", async () => {
        const { key, store } = await renderMenu(["b"], {
          nodes: [tank("b", 200)],
          edges: [],
        });
        const styleKey = uuid.create();
        const { config } = tank("a", 0, {
          label: { textStyle: { type: "named", key: styleKey } },
        });
        const inlines = {
          [styleKey]: { type: "fixed" as const, size: 31, weight: 650 },
        };
        act(() => {
          store.dispatch(Session.Schematic.copyProperties({ config, inlines }));
        });
        await open(getElement("b"));
        clickItem("Paste properties");
        fireEvent.click(
          await screen.findByRole("menuitem", { name: "Label", hidden: true }),
        );
        await waitFor(async () => {
          const { b } = await retrieveConfigs(key);
          expect(b).toMatchObject({ label: { textStyle: inlines[styleKey] } });
        });
      });

      it("should paste the value of a copied color of another project", async () => {
        const project = await client.projects.create({ name: uniqueName("project") });
        const owned = await client.colors.create({
          name: uniqueName("color"),
          light: "#00FF00",
          project: project.key,
        });
        const { key, store } = await renderMenu(["b"], {
          nodes: [tank("b", 200)],
          edges: [],
        });
        const { config } = tank("a", 0, {
          fillColor: { type: "named", key: owned.key },
        });
        act(() => {
          store.dispatch(Session.Schematic.copyProperties({ config, inlines: {} }));
        });
        await open(getElement("b"));
        clickItem("Paste properties");
        fireEvent.click(
          await screen.findByRole("menuitem", { name: "Style", hidden: true }),
        );
        await waitFor(async () => {
          const { b } = await retrieveConfigs(key);
          expect(b).toMatchObject({ fillColor: { type: "fixed", value: owned.light } });
        });
      });

      it("should undo a paste onto several symbols in one step", async () => {
        const { key, store } = await renderMenu(["a"], {
          nodes: NODES_WITH_RED,
          edges: [],
        });
        await copyFromA(key, store);
        await open(getElement("b"));
        clickItem("Paste properties");
        fireEvent.click(
          await screen.findByRole("menuitem", { name: "All", hidden: true }),
        );
        await waitFor(async () =>
          expect((await retrieveConfigs(key)).c).toMatchObject({ strokeColor: RED }),
        );
        await open(getPane());
        clickItem("Undo");
        await waitFor(async () => {
          const { b, c } = await retrieveConfigs(key);
          expect(["strokeColor" in b, "strokeColor" in c]).toEqual([false, false]);
        });
      });

      it("should paste onto the members of a locked group", async () => {
        const { key, store } = await renderMenu(["a"], {
          nodes: [
            NODES_WITH_RED[0],
            { ...NODES_WITH_RED[1], parent: "g" },
            NODES_WITH_RED[2],
            groupBox("g", true),
          ],
          edges: [],
        });
        await copyFromA(key, store, ["g", "b", "c"]);
        await pasteStyle("c");
        await waitFor(async () => {
          const configs = await retrieveConfigs(key);
          expect([configs.b, configs.c]).toMatchObject([
            { strokeColor: RED },
            { strokeColor: RED },
          ]);
        });
      });

      // A paste sets no field of a group box, so a copy shows that it is not a target.
      it("should copy from the one symbol of a selected group", async () => {
        const { key, store } = await renderMenu(["h", "a"], {
          nodes: [
            { ...NODES_WITH_RED[0], parent: "h" },
            NODES_WITH_RED[1],
            NODES_WITH_RED[2],
            groupBox("h"),
          ],
          edges: [],
        });
        await copyFromA(key, store);
        await pasteStyle("b");
        await waitFor(async () => {
          const configs = await retrieveConfigs(key);
          expect([configs.b, configs.c]).toMatchObject([
            { strokeColor: RED },
            { strokeColor: RED },
          ]);
        });
      });

      it("should copy on Mod+Alt+C and paste on Mod+Alt+V in the canvas", async () => {
        const { key, store } = await renderMenu(["a"], {
          nodes: NODES_WITH_RED,
          edges: [],
        });
        // The spec OS is Linux, where Mod is Ctrl.
        const held = { ctrlKey: true, altKey: true };
        let notBlocked = true;
        const tap = (code: string): void => {
          notBlocked = fireEvent.keyDown(getCanvas(), { code, ...held });
          fireEvent.keyUp(getCanvas(), { code, ...held });
        };
        const select = (selected: string[]): void => {
          store.dispatch(Session.Schematic.setSelected({ key, selected }));
        };
        getCanvas().focus();
        await act(async () => tap("KeyC"));
        // The command blocks the browser's own action, such as Chrome's inspector.
        expect(notBlocked).toBe(false);
        // A quick second press of V pastes again.
        await act(async () => {
          select(["b"]);
          tap("KeyV");
          select(["c"]);
          tap("KeyV");
        });
        await waitFor(async () => {
          const configs = await retrieveConfigs(key);
          expect([configs.b, configs.c]).toMatchObject([
            { strokeColor: RED },
            { strokeColor: RED },
          ]);
        });
        // The keys hold Mod+C and Mod+V, so the canvas must not copy and paste symbols.
        expect(Object.keys(await positionsOf(key)).sort()).toEqual(["a", "b", "c"]);
      });

      it("should paste a nominal rate only onto the lines that show a rate", async () => {
        const createFlow = async (dataType: DataType, unit = "") => {
          const { key } = await client.channels.create({
            name: uniqueName("flow"),
            dataType,
            virtual: true,
            unit,
          });
          return schematic.stateBindingZ.parse({
            key: "flow",
            source: { type: "channel", key },
          });
        };
        const [copied, rate, state] = await Promise.all([
          createFlow(DataType.FLOAT32, "psi"),
          createFlow(DataType.FLOAT32, "bar"),
          createFlow(DataType.BOOLEAN),
        ]);
        const line = (
          key: string,
          [source, target]: [string, string],
          flow: schematic.StateBinding,
        ) =>
          schematic.edgeZ.parse({
            key,
            source: { node: source, param: "8" },
            target: { node: target, param: "7" },
            config: { variant: "pipe", states: [flow] },
          });
        const { key, store } = await renderMenu(["rate", "state"], {
          nodes: NODES_WITH_RED,
          edges: [line("rate", ["a", "b"], rate), line("state", ["b", "c"], state)],
          // Each window has its own client, and the windows share what was copied.
          as: createTestClient(),
        });
        const config = schematic.edgeConfigZ.parse({
          variant: "pipe",
          states: [{ ...copied, bounds: { lower: 0, upper: 20 } }],
        });
        act(() => {
          store.dispatch(Session.Schematic.copyProperties({ config, inlines: {} }));
        });
        getCanvas().focus();
        await act(async () => {
          const held = { code: "KeyV", ctrlKey: true, altKey: true };
          fireEvent.keyDown(getCanvas(), held);
          fireEvent.keyUp(getCanvas(), held);
        });
        await waitFor(async () => {
          const configs = await retrieveConfigs(key);
          expect([configs.rate, configs.state]).toEqual([
            expect.objectContaining({
              states: [
                { ...rate, bounds: { lower: 0, upper: expect.closeTo(1.379, 3) } },
              ],
            }),
            expect.objectContaining({ states: [state] }),
          ]);
        });
      });

      it("should leave Mod+Alt+C to the browser outside the canvas", async () => {
        await renderMenu(["a"], { nodes: NODES_WITH_RED, edges: [] });
        act(() => (document.activeElement as HTMLElement | null)?.blur());
        expect(
          fireEvent.keyDown(document.body, {
            code: "KeyC",
            ctrlKey: true,
            altKey: true,
          }),
        ).toBe(true);
      });
    });

    it("should act on the symbol under the pointer in view mode", async () => {
      const { node } = await createReadout(uniqueName("Pressure"));
      await renderMenu([], { nodes: [node, NODES[0]], edges: [], editable: false });
      await open(getElement("v"));
      await findOpenLinePlot();
      expect(readMenuLabels()).toEqual([["Open line plot"], ["Enable editing"]]);
      fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
      await open(getElement("a"));
      expect(readMenuLabels()).toEqual([["Enable editing"]]);
    });

    it("should open the view-mode menu on Shift+F10 in the canvas", async () => {
      await renderMenu([], { editable: false });
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), {
          key: "Shift",
          code: "ShiftLeft",
          shiftKey: true,
        });
        fireEvent.keyDown(getCanvas(), { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { key: "Shift", code: "ShiftLeft" });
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
        fireEvent.keyDown(getCanvas(), { key: "ContextMenu", code: "ContextMenu" });
        fireEvent.keyUp(getCanvas(), { key: "ContextMenu", code: "ContextMenu" });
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
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      // The zoom control shows in both modes, so it proves the controls rendered.
      await screen.findByRole("button", { name: "Zoom" });
      return () =>
        documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.snap;
    };

    describe("lens picker", () => {
      const renderPicker = async () => {
        const { key, store, result } = await renderSchematic(Content, {
          schematic: { nodes: [TANK] },
          sessionState: { editable: false },
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        const active = await screen.findByRole("button", { name: "Active" });
        return {
          key,
          store,
          active,
          controls: screen.getByRole("button", { name: "Controls" }),
          lensOf: () =>
            documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.lens,
          faded: () =>
            result.container.querySelector(".pluto-schematic__node--faded") != null,
        };
      };

      it("should keep a clicked lens and stay shown until Escape", async () => {
        const { active, lensOf, faded } = await renderPicker();
        expect(faded()).toBe(false);
        expect(isControlPinned(active)).toBe(false);
        fireEvent.click(active);
        await waitFor(() => expect(lensOf()).toBe("active"));
        await waitFor(() => expect(faded()).toBe(true));
        expect(isControlPinned(active)).toBe(true);
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
        await waitFor(() => expect(lensOf()).toBe("all"));
        await waitFor(() => expect(faded()).toBe(false));
      });

      it("should preview a lens under the pointer and keep nothing", async () => {
        const { active, controls, lensOf, faded } = await renderPicker();
        fireEvent.pointerEnter(active, { pointerType: "mouse" });
        expect(faded()).toBe(false);
        await waitFor(() => expect(faded()).toBe(true));
        expect(lensOf()).toBe("all");
        const buttons = controls.parentElement;
        assertDefined(buttons);
        fireEvent.pointerLeave(buttons, { pointerType: "mouse" });
        await waitFor(() => expect(faded()).toBe(false));
        expect(lensOf()).toBe("all");
      });

      it("should preview the next button at once", async () => {
        const { active, controls, faded } = await renderPicker();
        const all = screen.getByRole("button", { name: "All" });
        fireEvent.pointerEnter(active, { pointerType: "mouse" });
        await waitFor(() => expect(faded()).toBe(true));
        fireEvent.pointerEnter(all, { pointerType: "mouse" });
        expect(faded()).toBe(false);
        fireEvent.pointerEnter(controls, { pointerType: "mouse" });
        expect(faded()).toBe(true);
      });

      it("should end a preview when editing hides the picker", async () => {
        const { key, store, active, faded } = await renderPicker();
        fireEvent.pointerEnter(active, { pointerType: "mouse" });
        await waitFor(() => expect(faded()).toBe(true));
        act(() => {
          store.dispatch(Session.Schematic.setEditable({ key, editable: true }));
        });
        await waitFor(() =>
          expect(screen.queryByRole("button", { name: "Active" })).toBeNull(),
        );
        act(() => {
          store.dispatch(Session.Schematic.setEditable({ key, editable: false }));
        });
        await screen.findByRole("button", { name: "Active" });
        expect(faded()).toBe(false);
      });

      it("should fade a line with no source, except under the pointer", async () => {
        const { store, key } = await renderSchematic(Content, {
          schematic: {
            nodes: [TANK, { ...TANK, key: "b", position: { x: 300, y: 0 } }],
            edges: [
              schematic.edgeZ.parse({
                key: "ab",
                source: { node: "a", param: "8" },
                target: { node: "b", param: "7" },
                config: { variant: "pipe" },
              }),
            ],
          },
          sessionState: { editable: false },
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        await waitForMeasured("a", "b");
        const wall = (): SVGPathElement => {
          const el = document.querySelector<SVGPathElement>(
            ".pluto-lines path[stroke]",
          );
          assertDefined(el);
          return el;
        };
        const faded = (): boolean =>
          wall().getAttribute("stroke")?.startsWith("color-mix(") === true;
        await waitFor(() => expect(faded()).toBe(false));
        act(() => {
          store.dispatch(Session.Schematic.setLens({ key, lens: "active" }));
        });
        await waitFor(() => expect(faded()).toBe(true));
        const { x, y } = box.center(box.construct(wall().getBoundingClientRect()));
        const at = { clientX: x, clientY: y, bubbles: true };
        fireEvent.pointerMove(getPane(), at);
        await waitFor(() => expect(faded()).toBe(false));
        fireEvent.pointerMove(getPane(), { ...at, clientY: y + 40 });
        await waitFor(() => expect(faded()).toBe(true));
      });

      it("should not preview on a touch", async () => {
        const { active, faded } = await renderPicker();
        fireEvent.pointerEnter(active, { pointerType: "touch" });
        await new Promise((resolve) => setTimeout(resolve, 200));
        expect(faded()).toBe(false);
      });

      it("should hide while the schematic is edited", async () => {
        await renderControls(true);
        expect(screen.queryByRole("button", { name: "Active" })).toBeNull();
      });
    });

    it("should draw over the text of the canvas", async () => {
      await renderControls(false);
      mountCanvasText();
      const zoom = screen.getByRole("button", { name: "Zoom" });
      zoom.scrollIntoView();
      const { left, top, width, height } = zoom.getBoundingClientRect();
      const covered = document.elementFromPoint(left + width / 2, top + height / 2);
      expect(covered).not.toBeNull();
      expect(zoom.contains(covered)).toBe(true);
    });

    it("should say how to edit while the schematic holds control", async () => {
      await renderSchematic(Content, {
        schematic: { nodes: [TANK] },
        sessionState: { editable: false },
        additionalRegistry: { ...STUB_REGISTRY, ...createControlRegistry(1) },
        visible: true,
      });
      fireEvent.click(await screen.findByRole("button", { name: "Acquire control" }));
      const edit = await screen.findByRole("button", { name: "Enable editing" });
      await waitFor(() => expect(edit.getAttribute("aria-disabled")).toBe("true"));
      fireEvent.pointerOver(edit, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        "Release control to edit",
      );
    });

    it("should say on the edit menu item how to edit while the schematic holds control", async () => {
      await openMenu({ ...EDIT, create: [framer.TYPE_RESOURCE_ID] }, 1);
      fireEvent.click(await screen.findByText("Take control"));
      await screen.findByRole("button", { name: "Release control" });
      fireEvent.contextMenu(getCanvas());
      const edit = await screen.findByRole("menuitem", { name: "Enable editing" });
      expect(edit.getAttribute("aria-disabled")).toBe("true");
      expect(edit.getAttribute("aria-description")).toBe("Release control to edit");
      fireEvent.pointerOver(edit, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe(
        "Release control to edit",
      );
    });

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
        fireEvent.keyDown(document.body, {
          key: "Control",
          code: "ControlLeft",
          ctrlKey: true,
        });
        fireEvent.keyDown(document.body, { key: "'", code: "Quote", ctrlKey: true });
        fireEvent.keyUp(document.body, { key: "'", code: "Quote", ctrlKey: true });
        fireEvent.keyUp(document.body, { key: "Control", code: "ControlLeft" });
      });
      await waitFor(() => expect(snapOf()?.disabled).toBe(true));
      expect(isControlPinned(toggle)).toBe(false);
    });
  });

  describe("control legend", () => {
    it("should hide while the schematic is edited", async () => {
      const command = await client.channels.create({
        name: uniqueName("command"),
        dataType: DataType.UINT8,
        virtual: true,
      });
      const holder = "Press sequence";

      // Reports that a sequence has control of the channel.
      class HeldStates extends aether.Leaf<typeof heldStatesZ> {
        static readonly TYPE = "ControlStates";
        override schema = heldStatesZ;

        override afterUpdate(): void {
          if (this.state.states.length > 0) return;
          this.setState((prev) => ({
            ...prev,
            states: [
              {
                subject: { key: "press", name: holder },
                resource: command.key,
                authority: 100,
                subjectColor: [255, 0, 0, 1],
                mine: false,
                ownAuthority: 1,
              },
            ],
          }));
        }
      }

      const { key, store } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            schematic.nodeZ.parse({
              key: "a",
              position: { x: 0, y: 0 },
              config: createValveNode({
                states: [
                  { key: "active", source: { type: "channel", command: command.key } },
                ],
              }),
            }),
          ],
        },
        sessionState: { editable: false },
        additionalRegistry: {
          ...STUB_REGISTRY,
          ...createControlRegistry(command.key),
          [HeldStates.TYPE]: HeldStates,
        },
        visible: true,
      });
      const setEditable = (editable: boolean): void =>
        act(() => {
          store.dispatch(Session.Schematic.setEditable({ key, editable }));
        });
      expect(await screen.findByText(holder)).toBeTruthy();
      setEditable(true);
      await waitFor(() => expect(screen.queryByText(holder)).toBeNull());
      setEditable(false);
      expect(await screen.findByText(holder)).toBeTruthy();
    });
  });

  describe("arrange keys", () => {
    // The nav bar binds Alt+A to the Arcs toolbar, outside any area.
    const ARCS: Nav.Toolbar = {
      key: "arcs",
      content: <div />,
      icon: <Icon.Arc />,
      tooltip: "Arcs",
      name: "Arcs",
      keys: ["Alt+A"],
    };
    const NAV_BINDINGS = { [Nav.toggleCommand(ARCS)]: ARCS.keys };

    const TANK = PSchematic.Node.createConfig({ variant: "tank" });

    const press = async (
      target: Element,
      init: { key: string; code: string; altKey?: boolean },
    ): Promise<void> =>
      await act(async () => {
        fireEvent.keyDown(target, init);
        fireEvent.keyUp(target, init);
      });

    const pressR = async (target: Element): Promise<void> =>
      await press(target, { key: "r", code: "KeyR" });

    const pressAltA = async (target: Element): Promise<void> =>
      await press(target, { key: "a", code: "KeyA", altKey: true });

    const renderTwoTanks = async (editable = true) => {
      const onToggle = vi.fn();
      const Bench = (): ReactElement => (
        <>
          <Nav.Menu
            items={ARCS}
            onSelect={() => {}}
            onStartHover={() => {}}
            onStopHover={() => {}}
            onToggle={onToggle}
            onPin={() => {}}
          />
          <Content />
        </>
      );
      const { key } = await renderSchematic(Bench, {
        bindings: NAV_BINDINGS,
        schematic: {
          nodes: [
            { key: "a", position: { x: 0, y: 0 }, config: TANK },
            { key: "b", position: { x: 200, y: 300 }, config: TANK },
          ],
        },
        sessionState: { editable, selected: ["a", "b"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("b"));
      const lefts = async (): Promise<number[]> =>
        (await client.schematics.retrieve(key)).nodes.map((n) => n.position.x);
      return { onToggle, lefts };
    };

    it("should rotate the selection on R while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: STUB_REGISTRY,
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
    });

    it("should align left on Alt+A, not open a toolbar, while the canvas has the focus", async () => {
      const { onToggle, lefts } = await renderTwoTanks();
      getCanvas().focus();
      await pressAltA(getCanvas());
      await waitFor(async () => expect(await lefts()).toEqual([0, 0]));
      expect(onToggle).not.toHaveBeenCalled();
    });

    it("should open the toolbar on Alt+A outside the canvas", async () => {
      const { onToggle, lefts } = await renderTwoTanks();
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      await pressAltA(document.body);
      expect(onToggle).toHaveBeenCalledOnce();
      expect(await lefts()).toEqual([0, 200]);
    });

    it("should open the toolbar on Alt+A on the canvas in view mode", async () => {
      const { onToggle, lefts } = await renderTwoTanks(false);
      getCanvas().focus();
      await pressAltA(getCanvas());
      expect(onToggle).toHaveBeenCalledOnce();
      expect(await lefts()).toEqual([0, 200]);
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
        additionalRegistry: STUB_REGISTRY,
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

    it("should keep the symbol under the pointer still on Alt+A", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "a", position: { x: 0, y: 0 }, config: TANK },
            { key: "b", position: { x: 200, y: 300 }, config: TANK },
          ],
        },
        sessionState: { editable: true, selected: ["a", "b"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("b"));
      fireEvent.mouseEnter(getElement("b"));
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), { code: "AltLeft", altKey: true });
        fireEvent.keyDown(getCanvas(), { code: "KeyA", altKey: true });
        fireEvent.keyUp(getCanvas(), { code: "KeyA", altKey: true });
        fireEvent.keyUp(getCanvas(), { code: "AltLeft" });
      });
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.map((n) => n.position)).toEqual([
          { x: 200, y: 0 },
          { x: 200, y: 300 },
        ]);
      });
    });

    it("should rotate the selection left on Shift+R while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      getCanvas().focus();
      await act(async () => {
        fireEvent.keyDown(getCanvas(), {
          key: "Shift",
          code: "ShiftLeft",
          shiftKey: true,
        });
        fireEvent.keyDown(getCanvas(), { key: "R", code: "KeyR", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { key: "R", code: "KeyR", shiftKey: true });
        fireEvent.keyUp(getCanvas(), { key: "Shift", code: "ShiftLeft" });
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
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        await waitFor(() => getElement("c"));
        getCanvas().focus();
        await act(async () => {
          const held = { altKey: true, shiftKey: true };
          fireEvent.keyDown(getCanvas(), { key: "Alt", code: "AltLeft", altKey: true });
          fireEvent.keyDown(getCanvas(), { code: "ShiftLeft", ...held });
          fireEvent.keyDown(getCanvas(), { code, ...held });
          fireEvent.keyUp(getCanvas(), { code, ...held });
          fireEvent.keyUp(getCanvas(), {
            key: "Shift",
            code: "ShiftLeft",
            altKey: true,
          });
          fireEvent.keyUp(getCanvas(), { key: "Alt", code: "AltLeft" });
        });
        await waitFor(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          const position = (k: string) => nodes.find((n) => n.key === k)?.position;
          expect([position("a"), position("c")]).toEqual([at(0), at(400)]);
          // The middle symbol lands its first handle on the grid, near the even spot.
          const b = position("b");
          expect(b?.[axis === "x" ? "y" : "x"]).toBe(0);
          expect(Math.abs((b?.[axis] ?? Infinity) - 200)).toBeLessThanOrEqual(
            Diagram.snap.GRID / 2,
          );
        });
      },
    );

    // Holds each modifier, then presses and lets go of the key with the modifiers held.
    const pressWith = async (
      code: string,
      modifiers: string[] = [],
      target: Element = getCanvas(),
    ): Promise<void> =>
      await act(async () => {
        const held = {
          altKey: modifiers.includes("Alt"),
          ctrlKey: modifiers.includes("Control"),
          shiftKey: modifiers.includes("Shift"),
        };
        for (const m of modifiers)
          fireEvent.keyDown(target, { code: `${m}Left`, ...held });
        fireEvent.keyDown(target, { code, ...held });
        fireEvent.keyUp(target, { code, ...held });
        for (const m of [...modifiers].reverse())
          fireEvent.keyUp(target, { code: `${m}Left` });
      });

    it.each([
      { trigger: "Alt+H", code: "KeyH", axis: "x", at: 100 },
      { trigger: "Alt+D", code: "KeyD", axis: "x", at: 200 },
      { trigger: "Alt+W", code: "KeyW", axis: "y", at: 0 },
      { trigger: "Alt+V", code: "KeyV", axis: "y", at: 100 },
      { trigger: "Alt+S", code: "KeyS", axis: "y", at: 200 },
    ] as const)(
      "should align the selection on $trigger",
      async ({ code, axis, at }) => {
        // Each key lands the tanks on its own line. The center and middle keys align to
        // the first tank along the other axis.
        const { key } = await renderSchematic(Content, {
          schematic: {
            nodes: [
              { key: "a", position: { x: 100, y: 0 }, config: TANK },
              { key: "b", position: { x: 0, y: 100 }, config: TANK },
              { key: "c", position: { x: 200, y: 200 }, config: TANK },
            ],
          },
          sessionState: { editable: true, selected: ["a", "b", "c"] },
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        await waitForMeasured("a", "b", "c");
        getCanvas().focus();
        await pressWith(code, ["Alt"]);
        await waitFor(async () => {
          const { nodes } = await client.schematics.retrieve(key);
          expect(nodes.map((n) => n.position[axis])).toEqual([at, at, at]);
        });
      },
    );

    it("should align a symbol to a locked symbol on Alt+A", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "t", position: { x: 100, y: 0 }, config: TANK, locked: true },
            { key: "v", position: { x: 300, y: 200 }, config: createValveNode() },
          ],
        },
        sessionState: { editable: true, selected: ["t", "v"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("v"));
      getCanvas().focus();
      await pressWith("KeyA", ["Alt"]);
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        const position = (k: string) => nodes.find((n) => n.key === k)?.position;
        expect([position("t"), position("v")]).toEqual([
          { x: 100, y: 0 },
          { x: 100, y: 200 },
        ]);
      });
    });

    it("should align to the locked symbol under the pointer on Alt+A", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "t", position: { x: 100, y: 0 }, config: TANK, locked: true },
            { key: "u", position: { x: 500, y: 0 }, config: TANK, locked: true },
            { key: "v", position: { x: 300, y: 200 }, config: createValveNode() },
          ],
        },
        sessionState: { editable: true, selected: ["t", "u", "v"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitForMeasured("u");
      // The focus scrolls the page, so it comes before the pointer finds the symbol. A
      // locked symbol lets the pointer through to the pane.
      getCanvas().focus();
      const at = box.center(box.construct(getElement("u")));
      fireEvent.mouseMove(getPane(), { clientX: at.x, clientY: at.y });
      await pressWith("KeyA", ["Alt"]);
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        const position = (k: string) => nodes.find((n) => n.key === k)?.position;
        expect([position("t"), position("u"), position("v")]).toEqual([
          { x: 100, y: 0 },
          { x: 500, y: 0 },
          { x: 500, y: 200 },
        ]);
      });
    });

    it("should flip the selection on Shift+H while the canvas has the focus", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [{ key: "v", position: { x: 0, y: 0 }, config: createValveNode() }],
        },
        sessionState: { editable: true, selected: ["v"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("v"));
      getCanvas().focus();
      await pressWith("KeyH", ["Shift"]);
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).v).toMatchObject({ mirrored: true }),
      );
    });

    it("should flip the selection vertically on Shift+V while the canvas has the focus", async () => {
      const valve = createValveNode({ orientation: "left" });
      const { key } = await renderSchematic(Content, {
        schematic: { nodes: [{ key: "v", position: { x: 0, y: 0 }, config: valve }] },
        sessionState: { editable: true, selected: ["v"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("v"));
      getCanvas().focus();
      await pressWith("KeyV", ["Shift"]);
      // A vertical flip of a symbol that faces left turns it to face right.
      await waitFor(async () =>
        expect((await retrieveConfigs(key)).v).toMatchObject({
          mirrored: true,
          orientation: "right",
        }),
      );
    });

    it.each([
      { trigger: "]", code: "BracketRight", modifiers: [] },
      { trigger: "[", code: "BracketLeft", modifiers: [] },
      { trigger: "Shift+H", code: "KeyH", modifiers: ["Shift"] },
    ])(
      "should leave the selection as it is on $trigger outside the canvas",
      async ({ code, modifiers }) => {
        const valve = createValveNode({ orientation: "left" });
        const { key } = await renderSchematic(Content, {
          schematic: {
            nodes: [
              { key: "a", position: { x: 0, y: 0 }, config: valve },
              { key: "b", position: { x: 10, y: 0 }, config: valve },
            ],
          },
          sessionState: { editable: true, selected: ["a"] },
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        await waitForMeasured("a", "b");
        const before = await client.schematics.retrieve(key);
        if (document.activeElement instanceof HTMLElement)
          document.activeElement.blur();
        await pressWith(code, modifiers, document.body);
        // R in the canvas comes after the key, so once it lands the key had its chance.
        getCanvas().focus();
        await pressR(getCanvas());
        await waitFor(async () =>
          expect((await retrieveConfigs(key)).a).toMatchObject({
            orientation: location.rotate("left", "clockwise"),
          }),
        );
        const after = await client.schematics.retrieve(key);
        expect(after.nodes.map((n) => n.zIndex)).toEqual(
          before.nodes.map((n) => n.zIndex),
        );
        expect((await retrieveConfigs(key)).a).toMatchObject({ mirrored: false });
      },
    );

    it("should lock the selection on Control+Shift+L outside the canvas", async () => {
      const { key } = await renderSchematic(Content, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("a"));
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      await pressWith("KeyL", ["Control", "Shift"], document.body);
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        expect(nodes.find((n) => n.key === "a")?.locked).toBe(true);
      });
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
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => getElement("c"));
      getCanvas().focus();
      await pressWith("KeyH", ["Alt", "Shift"]);
      await waitFor(async () => {
        const { nodes } = await client.schematics.retrieve(key);
        // The middle symbol lands its first handle on the grid, near the even spot.
        const b = nodes.find((n) => n.key === "b")?.position;
        expect(b?.y).toBe(0);
        expect(Math.abs((b?.x ?? Infinity) - 200)).toBeLessThanOrEqual(
          Diagram.snap.GRID / 2,
        );
      });
      const configs = await retrieveConfigs(key);
      expect(["a", "b", "c"].map((k) => configs[k])).toEqual(
        ["a", "b", "c"].map(() => expect.objectContaining({ mirrored: false })),
      );
    });

    it("should space the free symbols and leave a locked one on Alt+Shift+H", async () => {
      const at = (x: number) => ({ x, y: 0 });
      const { key } = await renderSchematic(Content, {
        schematic: {
          nodes: [
            { key: "a", position: at(0), config: createValveNode() },
            { key: "b", position: at(100), config: createValveNode() },
            { key: "c", position: at(400), config: createValveNode() },
            {
              key: "d",
              position: { x: 250, y: 200 },
              config: createValveNode(),
              locked: true,
            },
          ],
        },
        sessionState: { editable: true, selected: ["a", "b", "c", "d"] },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitForMeasured("a", "b", "c", "d");
      getCanvas().focus();
      await pressWith("KeyH", ["Alt", "Shift"]);
      await waitFor(async () => {
        const positions = await positionsOf(key);
        expect(Math.abs(positions.b.x - 200)).toBeLessThanOrEqual(
          Diagram.snap.GRID / 2,
        );
        expect(positions.d).toEqual({ x: 250, y: 200 });
      });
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
          additionalRegistry: STUB_REGISTRY,
          visible: true,
        });
        await waitForMeasured("a", "b");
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
        additionalRegistry: STUB_REGISTRY,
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

    // The keys hold a key listener, so a hook that re-renders on each drag frame would
    // drop and add that listener on each frame.
    it("should not re-render the arrange keys when a symbol moves", async () => {
      const { Counted, counts, reset } = createRenderCounter();
      // The keys mount inside the canvas, since an order change and a flip read where
      // the symbols draw.
      const Bench = (): ReactElement => (
        <SchematicBench>
          <Counted id="keys">
            <EditCommands />
          </Counted>
        </SchematicBench>
      );
      const { key } = await renderSchematic(Bench, {
        schematic: { nodes: [{ key: "a", position: { x: 0, y: 0 }, config: TANK }] },
        sessionState: { editable: true, selected: ["a"] },
        additionalRegistry: STUB_REGISTRY,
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

  describe("diagram commands from the palette", () => {
    const TANK = PSchematic.Node.createConfig({ variant: "tank" });

    // Renders the nodes in a row with the selection, then moves the focus out of the
    // canvas, as opening the palette does.
    const renderOutside = async (
      nodes: { key: string; config: schematic.NodeConfig }[],
      selected: string[],
    ) => {
      let context: Shortcut.ContextValue | undefined;
      const Bench = (): ReactElement => {
        context = Shortcut.useContext();
        return <Content />;
      };
      const rendered = await renderSchematic(Bench, {
        schematic: {
          nodes: nodes.map((n, i) => ({ ...n, position: { x: i * 200, y: 0 } })),
        },
        sessionState: { editable: true, selected },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitFor(() => nodes.forEach((n) => getElement(n.key)));
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      expect(getCanvas().contains(document.activeElement)).toBe(false);
      const run = async (command: string): Promise<void> => {
        expect(context?.available(command)).toBe(true);
        await act(async () => {
          expect(context?.run(command)).toBe(true);
        });
      };
      return { ...rendered, run };
    };

    it("should duplicate the selection from the palette outside the canvas", async () => {
      const { key, run } = await renderOutside([{ key: "a", config: TANK }], ["a"]);
      await run(Diagram.DUPLICATE_COMMAND);
      await waitFor(async () =>
        expect((await client.schematics.retrieve(key)).nodes).toHaveLength(2),
      );
    });

    it("should select the same kind from the palette outside the canvas", async () => {
      const { key, store, run } = await renderOutside(
        [
          { key: "a", config: TANK },
          { key: "b", config: TANK },
          { key: "c", config: createValveNode() },
        ],
        ["a"],
      );
      await run(Diagram.SELECT_KIND_COMMAND);
      await waitFor(() =>
        expect(
          documentIn(store.getState()[Session.Schematic.SLICE_NAME], key)?.selected,
        ).toEqual(["a", "b"]),
      );
    });

    it("should delete the selection from the palette outside the canvas", async () => {
      const { key, run } = await renderOutside(
        [
          { key: "a", config: TANK },
          { key: "b", config: TANK },
        ],
        ["a"],
      );
      await run(Diagram.DELETE_COMMAND);
      await waitFor(async () =>
        expect((await client.schematics.retrieve(key)).nodes.map((n) => n.key)).toEqual(
          ["b"],
        ),
      );
    });
  });

  describe("arrange tab", () => {
    const TANK = PSchematic.Node.createConfig({ variant: "tank" });
    // The drag handle ignores the first 15 px, then scales the rest by 1.25, so this
    // drag changes the gap by 10.
    const DRAG = 15 + 8;

    const Bench = (): ReactElement => (
      <>
        <Content />
        <TabToolbar />
      </>
    );

    const ACROSS: schematic.Node[] = [
      schematic.nodeZ.parse({ key: "a", position: { x: 0, y: 0 }, config: TANK }),
      schematic.nodeZ.parse({ key: "b", position: { x: 200, y: 0 }, config: TANK }),
    ];

    // The tanks, two 200 apart across by default, with the Arrange tab open on all.
    // Tanks with one shared gap wait for the tab to show it.
    const renderArrange = async (
      nodes = ACROSS,
      field = "Gap across",
      shared = true,
    ) => {
      const rendered = await renderSchematic(Bench, {
        schematic: { nodes },
        sessionState: {
          editable: true,
          toolbar: {
            selectedTab: "properties",
            selectedSymbolGroup: "general",
            symbolSet: "full",
            changing: false,
          },
        },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      // A person selects symbols that the canvas has drawn, and the tab measures them.
      await waitFor(() => getElement("b"));
      act(() => {
        rendered.store.dispatch(
          Session.Schematic.setSelected({
            key: rendered.key,
            selected: nodes.map((n) => n.key),
          }),
        );
      });
      fireEvent.click(await screen.findByRole("tab", { name: "Arrange" }));
      const gap = await screen.findByLabelText<HTMLInputElement>(field);
      // The tab measures the tanks on the frame after it opens.
      if (shared) await waitFor(() => expect(gap.value).toMatch(/^\d+$/));
      return { ...rendered, gap, shown: Number(gap.value) };
    };

    // The boxes of the two tanks differ in size, so only one line of the two boxes can
    // meet at a time.
    it.each<[name: string, still: string, at: (b: DOMRect) => number]>([
      ["Align symbols left", "a", (b) => b.left],
      ["Align symbols top", "a", (b) => b.top],
      ["Align symbols right", "b", (b) => b.right],
      ["Align symbols bottom", "b", (b) => b.bottom],
      ["Align symbols vertically", "a", (b) => (b.top + b.bottom) / 2],
      ["Align symbols horizontally", "a", (b) => (b.left + b.right) / 2],
    ])("should align the tanks with %s", async (name, still, at) => {
      const large = PSchematic.Node.createConfig({
        variant: "tank",
        dimensions: { width: 160, height: 200 },
      });
      await renderArrange(
        [
          ACROSS[0],
          schematic.nodeZ.parse({
            key: "b",
            position: { x: 240, y: 90 },
            config: large,
          }),
        ],
        "Gap across",
        false,
      );
      await waitForMeasured("a", "b");
      const line = at(getElement(still).getBoundingClientRect());
      fireEvent.click(screen.getByRole("button", { name }));
      await waitFor(() => {
        expect(at(getElement("a").getBoundingClientRect())).toBeCloseTo(line, 0);
        expect(at(getElement("b").getBoundingClientRect())).toBeCloseTo(line, 0);
      });
    });

    it.each([
      ["clockwise", { a: { x: 120, y: 120 }, b: { x: -120, y: 120 } }],
      ["counterclockwise", { a: { x: -120, y: 120 }, b: { x: 120, y: 120 } }],
    ] as const)(
      "should turn a column of two %s into a row",
      async (direction, positions) => {
        const column = ["a", "b"].map((key, i) =>
          schematic.nodeZ.parse({
            key,
            position: { x: 0, y: i * 240 },
            config: createValveNode(),
          }),
        );
        const { key } = await renderArrange(column, "Gap down");
        await waitForMeasured("a", "b");
        fireEvent.click(
          screen.getByRole("button", { name: `Rotate selection ${direction}` }),
        );
        await waitFor(async () => expect(await positionsOf(key)).toEqual(positions));
        const { a, b } = await retrieveConfigs(key);
        const orientation = location.rotate("left", direction);
        expect([a, b]).toMatchObject([{ orientation }, { orientation }]);
      },
    );

    it("should show the gap between the tanks", async () => {
      const { shown } = await renderArrange();
      const a = getElement("a").getBoundingClientRect();
      const b = getElement("b").getBoundingClientRect();
      // The canvas starts at a zoom of 1, so the gap on the screen is the gap.
      expect(shown).toBe(Math.round(b.left - a.right));
    });

    it("should place the tanks at a typed gap", async () => {
      const { key, gap, shown } = await renderArrange();
      const width = 200 - shown;
      fireEvent.change(gap, { target: { value: "30" } });
      fireEvent.blur(gap);
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: width + 30, y: 0 },
        }),
      );
      await waitFor(() => expect(gap.value).toBe("30"));
    });

    it("should change the gap by grid steps on a drag", async () => {
      const { key, gap, shown } = await renderArrange();
      const { release } = dragHandle(gap, DRAG);
      // A change of 10 snaps to two grid steps.
      await waitFor(() => expect(gap.value).toBe(String(shown + 12)));
      release();
      await waitFor(async () =>
        expect((await positionsOf(key)).b).toEqual({ x: 200 + 12, y: 0 }),
      );
    });

    it("should take back a gap drag with a pause in one undo step", async () => {
      const { key, gap } = await renderArrange();
      const { move, release } = dragHandle(gap, DRAG);
      await waitFor(async () => expect((await positionsOf(key)).b.x).toBe(200 + 12));
      // Longer than the window that joins moves.
      await act(async () => await sleep.sleep(TimeSpan.milliseconds(600)));
      // 24 px past the first 15 scale to a change of 30, five grid steps.
      move(15 + 24);
      await waitFor(async () => expect((await positionsOf(key)).b.x).toBe(200 + 30));
      release();
      await act(async () => {
        await client.schematics.undo(key);
      });
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 200, y: 0 },
        }),
      );
    });

    it("should change the gap by pixels on a drag while Alt is held", async () => {
      const { key, gap, shown } = await renderArrange();
      fireEvent.keyDown(document.body, { key: "Alt", code: "AltLeft", altKey: true });
      const { release } = dragHandle(gap, DRAG, { altKey: true });
      await waitFor(() => expect(gap.value).toBe(String(shown + 10)));
      release();
      fireEvent.keyUp(document.body, { key: "Alt", code: "AltLeft" });
      await waitFor(async () =>
        expect((await positionsOf(key)).b).toEqual({ x: 200 + 10, y: 0 }),
      );
    });

    it("should snap the gap when Alt was let go outside the window", async () => {
      const { key, gap, shown } = await renderArrange();
      // The key up goes to another window, so the page never sees it.
      fireEvent.keyDown(document.body, { key: "Alt", code: "AltLeft", altKey: true });
      const { release } = dragHandle(gap, DRAG);
      await waitFor(() => expect(gap.value).toBe(String(shown + 12)));
      release();
      await waitFor(async () =>
        expect((await positionsOf(key)).b).toEqual({ x: 200 + 12, y: 0 }),
      );
    });

    it("should leave a locked tank out of the gap", async () => {
      const locked = schematic.nodeZ.parse({
        key: "c",
        position: { x: 500, y: 0 },
        config: TANK,
        locked: true,
      });
      // The field shows the gap between the free tanks, and the locked one counts for
      // nothing.
      const { key, gap, shown } = await renderArrange([...ACROSS, locked]);
      fireEvent.change(gap, { target: { value: "30" } });
      fireEvent.blur(gap);
      await waitFor(async () =>
        expect(await positionsOf(key)).toEqual({
          a: { x: 0, y: 0 },
          b: { x: 200 - shown + 30, y: 0 },
          c: { x: 500, y: 0 },
        }),
      );
    });

    describe("label above the lower tank", () => {
      const labeled = (y: number): schematic.Node =>
        schematic.nodeZ.parse({
          key: "b",
          name: "Lower tank",
          position: { x: 0, y },
          config: PSchematic.Node.createConfig({ variant: "tank" }),
        });
      const top = schematic.nodeZ.parse({
        key: "a",
        position: { x: 0, y: 0 },
        config: TANK,
      });
      const DOWN = [top, labeled(300)];

      // The canvas zooms out to fit the tanks, so screen sizes divide by the zoom.
      const zoomOf = (): number => {
        const viewport = document.querySelector<HTMLElement>(".react-flow__viewport");
        return Number(/scale\(([\d.]+)\)/.exec(viewport?.style.transform ?? "")?.[1]);
      };

      const measure = () => {
        const zoom = zoomOf();
        const a = getElement("a").getBoundingClientRect();
        const b = getElement("b").getBoundingClientRect();
        const label = within(getElement("b"))
          .getByText("Lower tank")
          .closest(".pluto-grid__item")
          ?.getBoundingClientRect();
        assertDefined(label);
        return {
          aHeight: a.height / zoom,
          gap: (label.top - a.bottom) / zoom,
          lift: (b.top - label.top) / zoom,
        };
      };

      it("should measure the gap down to the top of the label", async () => {
        const { shown } = await renderArrange(DOWN, "Gap down");
        const { gap, lift } = measure();
        expect(lift).toBeGreaterThan(0);
        expect(shown).toBe(Math.round(gap));
      });

      it("should measure the gap down to a label that is nudged up", async () => {
        const places = schematic.placesZ.parse({
          items: [{ item: "label", side: "top", nudge: { x: 0, y: -40 } }],
        });
        const node = labeled(300);
        const config = schematic.nodeConfigZ.parse({ ...node.config, places });
        const { shown } = await renderArrange([top, { ...node, config }], "Gap down");
        const label = within(getElement("b"))
          .getByText("Lower tank")
          .closest(".pluto-grid__item > *");
        assertDefined(label);
        const gap =
          label.getBoundingClientRect().top -
          getElement("a").getBoundingClientRect().bottom;
        expect(shown).toBe(Math.round(gap / zoomOf()));
        expect(shown).toBeLessThan(Math.round(measure().gap));
      });

      it("should place the label of the lower tank at a typed gap", async () => {
        const { key, gap } = await renderArrange(DOWN, "Gap down");
        const { aHeight, lift } = measure();
        fireEvent.change(gap, { target: { value: "30" } });
        fireEvent.blur(gap);
        await waitFor(async () =>
          expect((await positionsOf(key)).b.y).toBeCloseTo(aHeight + 30 + lift, 0),
        );
      });

      it("should land the first handle of the labeled tank on the grid when spaced", async () => {
        const bottom = schematic.nodeZ.parse({
          key: "c",
          position: { x: 0, y: 700 },
          config: TANK,
        });
        const { key } = await renderArrange(
          [top, labeled(500), bottom],
          "Gap down",
          false,
        );
        fireEvent.click(getIconButton(document.body, "distribute-y"));
        await waitFor(async () => expect((await positionsOf(key)).b.y).not.toBe(500));
        const position = (await positionsOf(key)).b;
        const first = Diagram.measureNode("b", position, zoomOf()).handles[0];
        assertDefined(first);
        const { y } = first.absolutePosition;
        const grid = Diagram.snap.GRID;
        expect(Math.abs(y - Math.round(y / grid) * grid)).toBeLessThan(0.5);
      });
    });
  });

  describe("edits of several symbols", () => {
    const Bench = (): ReactElement => (
      <>
        <Content />
        <TabToolbar />
      </>
    );

    const PORTS = {
      source: { node: "a", param: "2" },
      target: { node: "b", param: "1" },
    };

    // Two symbols of different kinds with a line between them, both selected.
    const renderPair = async (a: string, b: string) => {
      const rendered = await renderSchematic(Bench, {
        schematic: {
          nodes: [a, b].map((name, i) => ({
            key: "ab"[i],
            position: { x: i * 240, y: 0 },
            config: createValveNode({ spec: { type: "builtin", name } }),
          })),
          edges: [{ key: "line", ...PORTS, config: { variant: "pipe" } }],
        },
        sessionState: {
          editable: true,
          selected: ["a", "b"],
          toolbar: {
            selectedTab: "properties",
            selectedSymbolGroup: "general",
            symbolSet: "full",
            changing: false,
          },
        },
        additionalRegistry: STUB_REGISTRY,
        visible: true,
      });
      await waitForMeasured("a", "b");
      await waitForDrawn("line");
      return rendered;
    };

    it("should take back a change of two symbols in one undo step and keep their line", async () => {
      const { key } = await renderPair("solenoid_valve", "valve");
      const specsOf = async () => {
        const { a, b } = await retrieveConfigs(key);
        return [a, b].map((config) => ("spec" in config ? config.spec : undefined));
      };
      const before = await specsOf();
      await pickSymbol("Ball");
      const ball = { type: "builtin", name: "ball_valve" };
      await waitFor(async () => expect(await specsOf()).toEqual([ball, ball]));
      expect(getElement("line")).toBeDefined();
      await act(async () => {
        await client.schematics.undo(key);
      });
      await waitFor(async () => expect(await specsOf()).toEqual(before));
      expect(getElement("line")).toBeDefined();
    });

    it("should draw one pick of Color on both symbols", async () => {
      await renderPair("filter", "strainer");
      fireEvent.click(await screen.findByRole("tab", { name: "Style" }));
      const strokeOf = (key: string): string => {
        const shape = getElement(key).querySelector(
          ".pluto-symbol__drawing [style*='stroke']",
        );
        assertDefined(shape);
        return getComputedStyle(shape).stroke;
      };
      const input = await waitFor(() => getHexInput("Color"));
      fireEvent.change(input, { target: { value: "ff0000" } });
      await waitFor(() =>
        expect(["a", "b"].map(strokeOf)).toEqual(["rgb(255, 0, 0)", "rgb(255, 0, 0)"]),
      );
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
            symbolSet: "full",
            changing: false,
          },
        },
        additionalRegistry: STUB_REGISTRY,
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
        fireEvent.keyDown(target, {
          key: "Control",
          code: "ControlLeft",
          ctrlKey: true,
        });
        fireEvent.keyDown(target, { key: "d", code: "KeyD", ctrlKey: true });
        fireEvent.keyUp(target, { key: "d", code: "KeyD", ctrlKey: true });
        fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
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

    it("should make a readout for a built-in JSON channel", async () => {
      const builtins = await client.channels.retrieve({ builtin: true });
      const ch = builtins.find((c) => c.dataType.equals(DataType.JSON));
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
        additionalRegistry: STUB_REGISTRY,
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
          variant: "readout",
          channel: ch.key,
        });
      });
    });
  });
});
