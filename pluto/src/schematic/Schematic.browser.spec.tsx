// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient, dispatchesTo, spyOnSend } from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { withMotionAsync } from "@synnaxlabs/lyra/styletest";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { id, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, waitFor, within } from "@testing-library/react";
import {
  type CSSProperties,
  type FC,
  Fragment,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useEffect,
  useState,
} from "react";
import { describe, expect, it, type Mock, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import type { Lens } from "@/schematic/lens";
import { PartsMenu } from "@/schematic/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { diagram } from "@/vis/diagram/aether";
import { BINDINGS } from "@/vis/diagram/testutil";
import { latestSample } from "@/vis/latestSample/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { symbolNode } from "@/vis/symbolNode/aether";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const PUMP: schematic.New["nodes"] = [
  {
    key: "n1",
    name: "Pump",
    position: { x: 0, y: 0 },
    config: { variant: "tank" },
  },
];

interface RenderOptions {
  editable?: boolean;
  lens?: Lens.Key;
  registry?: aether.ComponentRegistry;
  connectionStatus?: connection.Status;
  edges?: schematic.New["edges"];
  selected?: string[];
  onSelectionChange?: (keys: string[]) => void;
  /** Whether the schematic has a canvas menu. */
  menu?: boolean;
  /** Gives the schematic its theme. */
  Themed?: FC<PropsWithChildren>;
  children?: ReactNode;
}

// The schematic fills its parent, and React Flow shows no symbol without a size.
const SIZE: CSSProperties = { width: 400, height: 300 };

const renderSchematic = async (
  nodes: schematic.New["nodes"] = PUMP,
  {
    editable = true,
    lens,
    registry = {},
    connectionStatus,
    edges,
    selected = [],
    onSelectionChange = () => {},
    menu = true,
    Themed = Fragment,
    children,
  }: RenderOptions = {},
): Promise<{
  key: string;
  utils: ReturnType<typeof render>;
}> => {
  const project = await client.projects.create({ name: `project_${uuid.create()}` });
  const { key } = await client.schematics.create({
    project: project.key,
    name: "schematic",
    nodes,
    edges,
  });
  const wrapper = await createAsyncSynnaxWrapper({
    client,
    connectionStatus,
    additionalRegistry: { ...diagram.REGISTRY, ...registry },
    renderContext: canvasTest.record(),
    telemFactories: [],
    controlled: true,
  });
  // A tooltip that shows again does so at once, so a spec sees it before it settles.
  const View = (): ReactElement => (
    <Shortcut.Provider bindings={BINDINGS} os="Windows">
      <Tooltip.Config skipDelay={TimeSpan.HOUR}>
        <Errors.SuspenseBoundary loading={null}>
          <Schematic.Suspended schematicKey={key}>
            <Schematic.Schematic
              editable={editable}
              lens={lens}
              visible
              onEditableChange={() => {}}
              viewportMode="zoom"
              onViewportModeChange={() => {}}
              selected={selected}
              onSelectionChange={onSelectionChange}
              snap={{ disabled: true, mode: "partner" }}
              onSnapChange={() => {}}
              menu={menu ? <PartsMenu /> : undefined}
            >
              {children}
            </Schematic.Schematic>
          </Schematic.Suspended>
        </Errors.SuspenseBoundary>
      </Tooltip.Config>
    </Shortcut.Provider>
  );
  let utils!: ReturnType<typeof render>;
  await act(async () => {
    utils = render(
      <Themed>
        <div style={SIZE}>
          <View />
        </div>
      </Themed>,
      { wrapper },
    );
  });
  return { key, utils };
};

// Stand in for the worker components of a setpoint readback and tooltip.
const looseZ = z.object({}).loose();

class StubLatestSample extends aether.Leaf<typeof looseZ> {
  static readonly TYPE = latestSample.LatestSample.TYPE;
  override schema = looseZ;
}

const STUB_SAMPLE_REGISTRY: aether.ComponentRegistry = {
  [StubLatestSample.TYPE]: StubLatestSample,
};

const STALE_REGISTRY: aether.ComponentRegistry = {
  ...setpoint.REGISTRY,
  ...stalenessTest.createRegistry(readout.Numeric.TYPE, readout.Numeric.z),
  ...STUB_SAMPLE_REGISTRY,
};

describe("Schematic", () => {
  describe("lens", () => {
    // Returns the CSS filter of the pump, which the tank variant draws.
    const filterOf = (utils: ReturnType<typeof render>): string => {
      const el = utils.container.querySelector(".pluto-schematic__node");
      assertDefined(el);
      return getComputedStyle(el).filter;
    };

    it("should fade a symbol that its lens does not keep", async () => {
      const { utils } = await renderSchematic(PUMP, {
        editable: false,
        lens: "active",
      });
      await utils.findByText("Pump");
      await waitFor(() => expect(filterOf(utils)).toContain("url("));
    });

    it.each<[string, Pick<RenderOptions, "editable" | "lens">]>([
      ["with the lens that shows everything", { editable: false, lens: "all" }],
      ["while it is edited", { editable: true, lens: "active" }],
    ])("should fade nothing %s", async (_, options) => {
      const { utils } = await renderSchematic(PUMP, options);
      await utils.findByText("Pump");
      expect(filterOf(utils)).toBe("none");
    });

    it("should ease a symbol to one color matrix and back", async () => {
      const { utils } = await renderSchematic(PUMP, {
        editable: false,
        lens: "active",
      });
      await utils.findByText("Pump");
      await waitFor(() => expect(filterOf(utils)).toContain("url("));
      const id = /#([^")]+)/.exec(filterOf(utils))?.[1];
      assertDefined(id);
      expect(document.getElementById(id)?.querySelectorAll("*")).toHaveLength(1);
      const el = utils.container.querySelector(".pluto-schematic__node");
      assertDefined(el);
      // Every frame of the ease draws a partial fade, with no jump to either end.
      const strengths = async (move: () => void, end: RegExp): Promise<number[]> => {
        const seen: number[] = [];
        move();
        await waitFor(
          () => {
            const filter = filterOf(utils);
            const strength = /brightness\(([\d.]+)\)/.exec(filter)?.[1];
            if (strength != null) seen.push(Number(strength));
            expect(filter).toMatch(end);
          },
          { interval: 8 },
        );
        return seen;
      };
      const back = await withMotionAsync(() =>
        strengths(() => fireEvent.pointerEnter(el), /^none$/),
      );
      expect(back.length).toBeGreaterThan(0);
      expect(back).toEqual([...back].sort((a, b) => a - b));
      const out = await withMotionAsync(() =>
        strengths(() => fireEvent.pointerLeave(el), /url/),
      );
      expect(out.length).toBeGreaterThan(0);
      expect(out).toEqual([...out].sort((a, b) => b - a));
    });

    it("should fade to the ground of a new theme", async () => {
      let setDark = (_: boolean): void => {};
      const Themed = ({ children }: PropsWithChildren): ReactElement => {
        const [dark, set] = useState(false);
        setDark = set;
        return (
          <Theming.Provider
            el={null}
            theme={dark ? Theming.SYNNAX_DARK : Theming.SYNNAX_LIGHT}
          >
            {children}
          </Theming.Provider>
        );
      };
      const { utils } = await renderSchematic(PUMP, {
        editable: false,
        lens: "active",
        Themed,
      });
      await utils.findByText("Pump");
      const matrixOf = (filter: string): string | null | undefined => {
        const id = /#([^")]+)/.exec(filter)?.[1];
        assertDefined(id);
        return document
          .getElementById(id)
          ?.querySelector("feColorMatrix")
          ?.getAttribute("values");
      };
      await waitFor(() => expect(filterOf(utils)).toContain("url("));
      const light = filterOf(utils);
      const lightMatrix = matrixOf(light);
      assertDefined(lightMatrix);
      act(() => setDark(true));
      // WebKit draws the symbol again only when its filter names another element.
      await waitFor(() => expect(filterOf(utils)).not.toBe(light));
      const darkMatrix = matrixOf(filterOf(utils));
      assertDefined(darkMatrix);
      expect(darkMatrix).not.toBe(lightMatrix);
    });

    it("should show a faded symbol at full strength under the pointer", async () => {
      const { utils } = await renderSchematic(PUMP, {
        editable: false,
        lens: "active",
      });
      await utils.findByText("Pump");
      const el = utils.container.querySelector(".pluto-schematic__node");
      assertDefined(el);
      fireEvent.pointerEnter(el);
      await waitFor(() => expect(filterOf(utils)).toBe("none"));
      fireEvent.pointerLeave(el);
      await waitFor(() => expect(filterOf(utils)).toContain("url("));
    });
  });

  it("should send a label edit on the canvas as a path action", async () => {
    const { key, utils } = await renderSchematic();
    const label = await utils.findByText("Pump");
    const send = spyOnSend(client);
    // React Flow hides a node until it has a size, and a hidden element reads no
    // innerText.
    await waitFor(() => expect(label).toBeVisible());
    fireEvent.dblClick(label);
    label.innerText = "Valve";
    fireEvent.keyDown(label, { key: "Enter" });
    await waitFor(() =>
      expect(dispatchesTo(send, "/schematic/dispatch", key)[0]).toMatchObject({
        actions: [
          {
            type: "set",
            set: {
              path: ["nodes", "n1", "name"],
              value: "Valve",
            },
          },
        ],
      }),
    );
    await waitFor(async () =>
      expect((await client.schematics.retrieve({ key })).nodes[0].name).toBe("Valve"),
    );
  });

  describe("canvas menu", () => {
    const node = (utils: ReturnType<typeof render>): HTMLElement => {
      const el = utils.container.querySelector<HTMLElement>(
        ".react-flow__node[data-id='n1']",
      );
      if (el == null) throw new Error("the canvas drew no node n1");
      return el;
    };

    const pane = (utils: ReturnType<typeof render>): HTMLElement => {
      const el = utils.container.querySelector<HTMLElement>(".react-flow__pane");
      if (el == null) throw new Error("the canvas drew no pane");
      return el;
    };

    it("should delete the selected nodes", async () => {
      const onSelectionChange = vi.fn();
      const { key, utils } = await renderSchematic(PUMP, {
        selected: ["n1"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils));
      fireEvent.click(
        await utils.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      expect(onSelectionChange).toHaveBeenLastCalledWith([]);
      await waitFor(async () =>
        expect((await client.schematics.retrieve({ key })).nodes).toEqual([]),
      );
    });

    it("should show no Delete with nothing selected", async () => {
      const { utils } = await renderSchematic();
      await utils.findByText("Pump");
      fireEvent.contextMenu(pane(utils));
      await utils.findAllByRole("menuitem", { hidden: true });
      expect(
        utils.queryByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeNull();
    });

    it("should select a node outside the selection on a right click", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(PUMP, { onSelectionChange });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils));
      expect(onSelectionChange).toHaveBeenCalledWith(["n1"]);
    });

    it("should keep the selection on a right click of a selected node", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(PUMP, {
        selected: ["n1"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils));
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    // fireEvent returns false when a handler prevents the default, which keeps the
    // webview from opening its own menu.
    const pressMenuKey = async (target: Element): Promise<boolean> => {
      let kept = true;
      await act(async () => {
        fireEvent.keyDown(target, { key: "Shift", code: "ShiftLeft", shiftKey: true });
        kept = fireEvent.keyDown(target, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(target, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(target, { key: "Shift", code: "ShiftLeft" });
      });
      return kept;
    };

    it("should open the menu of the selection on Shift+F10 in the canvas", async () => {
      const { utils } = await renderSchematic(PUMP, { selected: ["n1"] });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      expect(await pressMenuKey(container)).toBe(false);
      expect(
        await utils.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
    });

    it("should open the menu on the Menu key in the canvas", async () => {
      const { utils } = await renderSchematic(PUMP, { selected: ["n1"] });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      const kept: boolean[] = [];
      await act(async () => {
        kept.push(
          fireEvent.keyDown(container, { key: "ContextMenu", code: "ContextMenu" }),
        );
        kept.push(
          fireEvent.keyUp(container, { key: "ContextMenu", code: "ContextMenu" }),
        );
      });
      expect(kept).toEqual([false, false]);
      expect(
        await utils.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
    });

    it("should leave the menu closed on Shift+F10 outside the canvas", async () => {
      const { utils } = await renderSchematic(PUMP, { selected: ["n1"] });
      await utils.findByText("Pump");
      const outside = document.createElement("button");
      document.body.appendChild(outside);
      outside.focus();
      expect(await pressMenuKey(outside)).toBe(true);
      outside.remove();
      expect(utils.queryByRole("menuitem", { hidden: true })).toBeNull();
    });

    it("should leave the menu keys to the browser without a menu", async () => {
      const { utils } = await renderSchematic(PUMP, { selected: ["n1"], menu: false });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      expect(await pressMenuKey(container)).toBe(true);
    });

    const TANKS: schematic.New["nodes"] = [
      ...PUMP,
      { key: "n2", position: { x: 200, y: 0 }, config: { variant: "tank" } },
    ];

    const pressSelectKind = async (target: Element): Promise<void> =>
      await act(async () => {
        fireEvent.keyDown(target, {
          key: "Control",
          code: "ControlLeft",
          ctrlKey: true,
        });
        fireEvent.keyDown(target, {
          key: "Alt",
          code: "AltLeft",
          ctrlKey: true,
          altKey: true,
        });
        fireEvent.keyDown(target, {
          key: "a",
          code: "KeyA",
          ctrlKey: true,
          altKey: true,
        });
        fireEvent.keyUp(target, {
          key: "a",
          code: "KeyA",
          ctrlKey: true,
          altKey: true,
        });
        fireEvent.keyUp(target, { key: "Alt", code: "AltLeft", ctrlKey: true });
        fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
      });

    it("should select the same kind on Control+Alt+A in the canvas", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(TANKS, {
        selected: ["n1"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      await pressSelectKind(container);
      expect(onSelectionChange).toHaveBeenCalledWith(["n1", "n2"]);
    });

    it("should leave the selection on Control+Alt+A outside the canvas", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(TANKS, {
        selected: ["n1"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      const outside = document.createElement("button");
      document.body.appendChild(outside);
      outside.focus();
      await pressSelectKind(outside);
      outside.remove();
      expect(onSelectionChange).not.toHaveBeenCalled();
    });

    it("should open the menu on Shift+F10 in view mode", async () => {
      const { utils } = await renderSchematic(PUMP, { editable: false });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      await pressMenuKey(container);
      expect(await utils.findByRole("menu", { hidden: true })).toBeTruthy();
    });

    it.each([
      { editable: true, items: ["Zoom to fit", "Zoom to 100%"] },
      { editable: false, items: ["Zoom to fit"] },
    ])(
      "should offer $items on the empty canvas when editable is $editable",
      async ({ editable, items }) => {
        const { utils } = await renderSchematic(PUMP, { editable });
        await utils.findByText("Pump");
        fireEvent.contextMenu(pane(utils));
        await utils.findAllByRole("menuitem", { hidden: true });
        expect(
          utils.queryAllByRole("menuitem", { name: /^Zoom/, hidden: true }),
        ).toHaveLength(items.length);
        for (const item of items)
          expect(
            utils.getByRole("menuitem", { name: new RegExp(`^${item}`), hidden: true }),
          ).toBeTruthy();
      },
    );

    it("should offer no zoom items on a symbol", async () => {
      const { utils } = await renderSchematic();
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils));
      await utils.findAllByRole("menuitem", { hidden: true });
      expect(utils.queryByRole("menuitem", { name: /^Zoom/, hidden: true })).toBeNull();
    });

    it("should clear the selection on a right click of the empty canvas", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(PUMP, {
        selected: ["n1"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(pane(utils));
      expect(onSelectionChange).toHaveBeenCalledWith([]);
    });
  });

  describe("escape", () => {
    const renderFocused = async (selected: string[]) => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(PUMP, { selected, onSelectionChange });
      await utils.findByText("Pump");
      const container = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (container == null) throw new Error("the schematic drew no container");
      container.focus();
      onSelectionChange.mockClear();
      return { container, onSelectionChange };
    };

    // Returns false when a command took the key, since it then prevents its default.
    const pressEscape = async (target: HTMLElement): Promise<boolean> => {
      let free = true;
      await act(async () => {
        free = fireEvent.keyDown(target, { key: "Escape", code: "Escape" });
        fireEvent.keyUp(target, { key: "Escape", code: "Escape" });
      });
      return free;
    };

    it("should clear the selection on Escape and take the key", async () => {
      const { container, onSelectionChange } = await renderFocused(["n1"]);
      expect(await pressEscape(container)).toBe(false);
      expect(onSelectionChange).toHaveBeenCalledWith([]);
    });

    it("should leave Escape to the next area with nothing selected", async () => {
      const { container, onSelectionChange } = await renderFocused([]);
      expect(await pressEscape(container)).toBe(true);
      expect(onSelectionChange).not.toHaveBeenCalled();
    });
  });

  describe("children", () => {
    const Opener = (): ReactElement => {
      const open = Schematic.Menu.useOpen();
      const handleClick = () =>
        open({
          keys: [],
          at: { x: 10, y: 10 },
          items: <Menu.Item itemKey="extra">Extra</Menu.Item>,
        });
      return <button onClick={handleClick}>Open</button>;
    };

    it("should open the menu with the items of a child on top", async () => {
      const { utils } = await renderSchematic(PUMP, { children: <Opener /> });
      fireEvent.click(await utils.findByText("Open"));
      const items = await utils.findAllByRole("menuitem", { hidden: true });
      expect(items[0].textContent).toContain("Extra");
      expect(items.length).toBeGreaterThan(1);
    });

    interface HighlighterProps {
      keys: string[];
    }

    const Highlighter = ({ keys }: HighlighterProps): ReactElement => {
      const highlight = Schematic.useHighlight();
      return (
        <>
          <button onClick={() => highlight(keys)}>Outline</button>
          <button onClick={() => highlight([])}>Clear</button>
        </>
      );
    };

    const RemovableHighlighter = (): ReactElement => {
      const [shown, setShown] = useState(true);
      return (
        <>
          {shown && <Highlighter keys={["n1"]} />}
          <button onClick={() => setShown(false)}>Remove</button>
        </>
      );
    };

    const symbolMarked = (container: HTMLElement): Element | null =>
      container.querySelector(
        ".react-flow__node[data-id='n1'] > .pluto-schematic__node--highlighted",
      );

    it("should outline the symbol that a child highlights", async () => {
      const { utils } = await renderSchematic(PUMP, {
        children: <Highlighter keys={["n1"]} />,
      });
      await utils.findByText("Pump");
      expect(symbolMarked(utils.container)).toBeNull();
      fireEvent.click(utils.getByText("Outline"));
      await waitFor(() => expect(symbolMarked(utils.container)).not.toBeNull());
      fireEvent.click(utils.getByText("Clear"));
      await waitFor(() => expect(symbolMarked(utils.container)).toBeNull());
    });

    it("should draw the hover outline over the selection ring", async () => {
      // The spec has no theme, so it sets the two ring colors itself.
      const HOVER = "rgb(1, 2, 3)";
      const RING = "rgb(4, 5, 6)";
      document.body.style.setProperty("--pluto-primary-z", HOVER);
      document.body.style.setProperty("--pluto-primary-z-60", RING);
      onTestFinished(() => {
        document.body.style.removeProperty("--pluto-primary-z");
        document.body.style.removeProperty("--pluto-primary-z-60");
      });
      const { utils } = await renderSchematic(
        [
          ...PUMP,
          { key: "n2", position: { x: 200, y: 0 }, config: { variant: "tank" } },
        ],
        { selected: ["n1"], children: <Highlighter keys={["n1", "n2"]} /> },
      );
      await utils.findByText("Pump");
      const outline = (key: string): string => {
        const node = utils.container.querySelector(
          `.react-flow__node[data-id='${key}']`,
        );
        assertDefined(node);
        return getComputedStyle(node).outlineColor;
      };
      expect(outline("n1")).toBe(RING);
      fireEvent.click(utils.getByText("Outline"));
      await waitFor(() => expect(symbolMarked(utils.container)).not.toBeNull());
      expect(outline("n1")).toBe(HOVER);
      expect(outline("n2")).toBe(HOVER);
    });

    it("should clear the outline when the child that set it unmounts", async () => {
      const { utils } = await renderSchematic(PUMP, {
        children: <RemovableHighlighter />,
      });
      await utils.findByText("Pump");
      fireEvent.click(utils.getByText("Outline"));
      await waitFor(() => expect(symbolMarked(utils.container)).not.toBeNull());
      fireEvent.click(utils.getByText("Remove"));
      await waitFor(() => expect(symbolMarked(utils.container)).toBeNull());
    });

    const Selector = (): ReactElement => {
      const select = Schematic.useSelect();
      const [picked, setPicked] = useState<string[]>([]);
      return (
        <button onClick={() => setPicked(select(["g1", "n1", "n2"]))}>
          Select {picked.join(" ")}
        </button>
      );
    };

    it("should select from a child with the lines that a selected group holds", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(
        [
          { key: "g1", position: { x: -20, y: -40 }, config: { variant: "group_box" } },
          {
            key: "n1",
            position: { x: 0, y: 0 },
            config: { variant: "tank" },
            parent: "g1",
          },
          {
            key: "n2",
            position: { x: 100, y: 0 },
            config: { variant: "tank" },
            parent: "g1",
          },
        ],
        {
          edges: [
            {
              key: "e1",
              source: { node: "n1", param: "1" },
              target: { node: "n2", param: "2" },
              config: { variant: "pipe" },
            },
          ],
          onSelectionChange,
          children: <Selector />,
        },
      );
      fireEvent.click(await utils.findByText("Select"));
      expect(onSelectionChange).toHaveBeenLastCalledWith(["g1", "n1", "n2", "e1"]);
      await utils.findByText("Select g1 n1 n2 e1");
    });
  });

  it("should size a group box of 0.62 from the nodes it holds", async () => {
    const { utils } = await renderSchematic([
      {
        key: "g1",
        position: { x: -20, y: -40 },
        config: {
          variant: "group_box",
          label: { hidden: true },
          padding: { top: 40, right: 20, bottom: 20, left: 20 },
        },
      },
      {
        key: "n1",
        position: { x: 0, y: 0 },
        config: { variant: "tank" },
        parent: "g1",
      },
      {
        key: "n2",
        position: { x: 100, y: 60 },
        config: { variant: "tank" },
        parent: "g1",
      },
    ]);
    // The box ends 20 px past the far corner of n2.
    await waitFor(() => {
      const box = utils.container.querySelector<HTMLElement>(".pluto-group-box");
      const n2 = utils.container.querySelector<HTMLElement>(
        ".react-flow__node[data-id='n2']",
      );
      assertDefined(n2);
      expect(n2.offsetWidth).toBeGreaterThan(0);
      expect(box?.style.width).toBe(`${20 + 100 + n2.offsetWidth + 20}px`);
      expect(box?.style.height).toBe(`${40 + 60 + n2.offsetHeight + 20}px`);
    });
  });

  describe("menu", () => {
    const TANKS: schematic.New["nodes"] = [
      ...PUMP,
      { key: "n2", position: { x: 200, y: 0 }, config: { variant: "tank" } },
    ];
    const GROUP: schematic.New["nodes"] = [
      { key: "g1", position: xy.ZERO, config: { variant: "group_box" } },
      ...TANKS.map((n) => ({ ...n, parent: "g1" })),
    ];
    const ALL = ["g1", "n1", "n2"];

    it.each([
      ["Duplicate", "CtrlD", TANKS, ["n1", "n2"], 4],
      ["Group", "CtrlG", TANKS, ["n1", "n2"], 3],
      ["Ungroup", "CtrlShiftG", GROUP, ALL, 2],
    ])(
      "should show the keys of %s and edit the schematic",
      async (name, keys, nodes, selected, count) => {
        const { key, utils } = await renderSchematic(nodes, { selected });
        await utils.findByText("Pump");
        const node = utils.container.querySelector(".react-flow__node[data-id='n1']");
        assertDefined(node);
        fireEvent.contextMenu(node);
        const item = (await utils.findByText(name)).closest("button");
        assertDefined(item);
        expect(within(item).getByLabelText("shortcut").textContent).toBe(keys);
        fireEvent.click(item);
        await waitFor(async () =>
          expect((await client.schematics.retrieve({ key })).nodes).toHaveLength(count),
        );
      },
    );
  });

  describe("group lock", () => {
    const createGroup = (locked: boolean): schematic.New["nodes"] => [
      {
        key: "g1",
        position: { x: -20, y: -40 },
        locked,
        config: { variant: "group_box" },
      },
      {
        key: "n1",
        position: { x: 0, y: 0 },
        config: { variant: "tank" },
        parent: "g1",
      },
    ];

    it.each([false, true])(
      "should store the lock of a group box on its node when locked is %s",
      async (locked) => {
        const { key, utils } = await renderSchematic(createGroup(locked), {
          selected: ["g1"],
        });
        const send = spyOnSend(client);
        const chip = await waitFor(() => {
          const el = utils.container.querySelector<HTMLElement>(
            ".pluto-group-box__lock",
          );
          if (el == null) throw new Error("the group box drew no lock chip");
          return el;
        });
        fireEvent.click(chip);
        await waitFor(() =>
          expect(dispatchesTo(send, "/schematic/dispatch", key)[0]).toMatchObject({
            actions: [
              { type: "set", set: { path: ["nodes", "g1", "locked"], value: !locked } },
            ],
          }),
        );
        await waitFor(async () =>
          expect(
            (await client.schematics.retrieve({ key })).nodes.find(
              (n) => n.key === "g1",
            )?.locked,
          ).toBe(!locked),
        );
      },
    );
  });

  describe("lock", () => {
    const TANKS: schematic.New["nodes"] = [
      ...PUMP,
      { key: "n2", position: { x: 200, y: 0 }, config: { variant: "tank" } },
    ];
    const lockedOf = (nodes: schematic.New["nodes"], ...keys: string[]) =>
      nodes?.map((n) => (keys.includes(n.key) ? { ...n, locked: true } : n));
    const node = (utils: ReturnType<typeof render>, key: string): HTMLElement => {
      const el = utils.container.querySelector<HTMLElement>(
        `.react-flow__node[data-id='${key}']`,
      );
      if (el == null) throw new Error(`the canvas drew no node ${key}`);
      return el;
    };
    const pane = (utils: ReturnType<typeof render>): HTMLElement => {
      const el = utils.container.querySelector<HTMLElement>(".react-flow__pane");
      if (el == null) throw new Error("the canvas drew no pane");
      return el;
    };
    const lockOf = async (key: string): Promise<Record<string, boolean>> =>
      Object.fromEntries(
        (await client.schematics.retrieve({ key })).nodes.map((n) => [n.key, n.locked]),
      );
    const container = (utils: ReturnType<typeof render>): HTMLElement => {
      const el = utils.container.querySelector<HTMLElement>(
        ".pluto-diagram__container",
      );
      if (el == null) throw new Error("the schematic drew no container");
      return el;
    };
    const pressWith = async (target: Element, code: string, shift = false) =>
      await act(async () => {
        const mods = { ctrlKey: true, shiftKey: shift };
        fireEvent.keyDown(target, {
          key: "Control",
          code: "ControlLeft",
          ctrlKey: true,
        });
        if (shift) fireEvent.keyDown(target, { code: "ShiftLeft", ...mods });
        fireEvent.keyDown(target, { code, ...mods });
        fireEvent.keyUp(target, { code, ...mods });
        if (shift)
          fireEvent.keyUp(target, { key: "Shift", code: "ShiftLeft", ctrlKey: true });
        fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
      });

    it("should lock a symbol from its menu", async () => {
      const { key, utils } = await renderSchematic(TANKS);
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils, "n1"));
      fireEvent.click(
        await utils.findByRole("menuitem", { name: /^Lock/, hidden: true }),
      );
      await waitFor(async () =>
        expect(await lockOf(key)).toEqual({ n1: true, n2: false }),
      );
    });

    // The second client stands in for another Console that edits the schematic.
    it("should show a lock and an order change from another client", async () => {
      const { key, utils } = await renderSchematic(TANKS);
      await utils.findByText("Pump");
      const remote = createTestClient();
      await remote.schematics.retrieve({ key });
      await act(async () => {
        await remote.schematics.dispatch(key, [
          schematic.set({ path: ["nodes", "n1", "locked"], value: true }),
          schematic.set({ path: ["nodes", "n2", "zIndex"], value: 5 }),
        ]);
      });
      await waitFor(() => {
        expect(node(utils, "n1").classList.contains("selectable")).toBe(false);
        expect(node(utils, "n2").style.zIndex).toBe("5");
      });
      expect(node(utils, "n2").classList.contains("selectable")).toBe(true);
    });

    it("should offer Copy and Unlock alone of the edits on a locked symbol", async () => {
      const { utils } = await renderSchematic(lockedOf(TANKS, "n1"));
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils, "n1"));
      await utils.findByRole("menuitem", { name: /^Unlock/, hidden: true });
      const names = utils
        .getAllByRole("menuitem", { hidden: true })
        .map((el) => el.textContent ?? "");
      expect(names.some((n) => n.startsWith("Copy"))).toBe(true);
      for (const edit of ["Cut", "Delete", "Lock", "Select connected"])
        expect(names.some((n) => n.startsWith(edit))).toBe(false);
    });

    it("should unlock every locked item from the canvas menu", async () => {
      const { key, utils } = await renderSchematic(lockedOf(TANKS, "n1", "n2"));
      await utils.findByText("Pump");
      fireEvent.contextMenu(pane(utils));
      fireEvent.click(
        await utils.findByRole("menuitem", { name: /^Unlock all/, hidden: true }),
      );
      await waitFor(async () =>
        expect(await lockOf(key)).toEqual({ n1: false, n2: false }),
      );
    });

    it("should offer no Unlock all with nothing locked", async () => {
      const { utils } = await renderSchematic(TANKS);
      await utils.findByText("Pump");
      fireEvent.contextMenu(pane(utils));
      await utils.findAllByRole("menuitem", { hidden: true });
      expect(
        utils.queryByRole("menuitem", { name: /^Unlock/, hidden: true }),
      ).toBeNull();
    });

    it("should keep a locked symbol through a delete of the selection", async () => {
      const { key, utils } = await renderSchematic(lockedOf(TANKS, "n1"), {
        selected: ["n1", "n2"],
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils, "n2"));
      fireEvent.click(
        await utils.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      await waitFor(async () =>
        expect(
          (await client.schematics.retrieve({ key })).nodes.map((n) => n.key),
        ).toEqual(["n1"]),
      );
    });

    it("should leave a locked symbol out of select all", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(lockedOf(TANKS, "n1"), {
        onSelectionChange,
      });
      await utils.findByText("Pump");
      container(utils).focus();
      await pressWith(container(utils), "KeyA");
      expect(onSelectionChange).toHaveBeenLastCalledWith(["n2"]);
    });

    it("should lock the selection on Shift+Control+L, and unlock it on the next", async () => {
      const { key, utils } = await renderSchematic(TANKS, { selected: ["n1"] });
      await utils.findByText("Pump");
      container(utils).focus();
      await pressWith(container(utils), "KeyL", true);
      await waitFor(async () => expect((await lockOf(key)).n1).toBe(true));
      await pressWith(container(utils), "KeyL", true);
      await waitFor(async () => expect((await lockOf(key)).n1).toBe(false));
    });

    const LINE: schematic.New["edges"] = [
      {
        key: "e",
        source: { node: "n1", param: "1" },
        target: { node: "n2", param: "1" },
        config: { variant: "pipe" },
      },
    ];
    const GROUPED: schematic.New["nodes"] = [
      { key: "g", position: { x: -20, y: -20 }, config: { variant: "group_box" } },
      ...(TANKS ?? []).map((n) => ({ ...n, parent: "g" })),
    ];
    type OnSelectionChange = Mock<(keys: string[]) => void>;
    const lastSelected = (fn: OnSelectionChange): string[] =>
      [...(fn.mock.lastCall?.[0] ?? [])].sort();
    const parentsOf = async (
      key: string,
    ): Promise<Record<string, string | undefined>> =>
      Object.fromEntries(
        (await client.schematics.retrieve({ key })).nodes.map((n) => [n.key, n.parent]),
      );

    it("should group the selection and the lines it holds on Control+G", async () => {
      const onSelectionChange: OnSelectionChange = vi.fn();
      const { key, utils } = await renderSchematic(TANKS, {
        edges: LINE,
        selected: ["n1", "n2"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      container(utils).focus();
      await pressWith(container(utils), "KeyG");
      await waitFor(async () => {
        const parents = await parentsOf(key);
        expect(parents.n1).toBeDefined();
        expect(parents.n2).toBe(parents.n1);
      });
      const group = (await parentsOf(key)).n1 ?? "";
      expect(lastSelected(onSelectionChange)).toEqual([group, "n1", "n2", "e"].sort());
    });

    it("should not group a locked selection on Control+G", async () => {
      const onSelectionChange = vi.fn();
      const { key, utils } = await renderSchematic(lockedOf(TANKS, "n1", "n2"), {
        selected: ["n1", "n2"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      container(utils).focus();
      await pressWith(container(utils), "KeyG");
      expect(onSelectionChange).not.toHaveBeenCalled();
      expect(await parentsOf(key)).toEqual({ n1: undefined, n2: undefined });
    });

    it("should not ungroup a locked group on Shift+Control+G", async () => {
      const onSelectionChange = vi.fn();
      const { key, utils } = await renderSchematic(lockedOf(GROUPED, "g"), {
        selected: ["g", "n1", "n2"],
        onSelectionChange,
      });
      await utils.findByText("Pump");
      container(utils).focus();
      await pressWith(container(utils), "KeyG", true);
      expect(onSelectionChange).not.toHaveBeenCalled();
      expect(await parentsOf(key)).toEqual({ g: undefined, n1: "g", n2: "g" });
    });

    it("should select a locked member of a group alone on a right click and offer to unlock it", async () => {
      const onSelectionChange = vi.fn();
      const { utils } = await renderSchematic(lockedOf(GROUPED, "n1"), {
        onSelectionChange,
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils, "n1"));
      await utils.findByRole("menuitem", { name: /^Unlock/, hidden: true });
      expect(onSelectionChange).toHaveBeenLastCalledWith(["n1"]);
    });

    it("should give a group and the line it holds the group menu", async () => {
      const onSelectionChange: OnSelectionChange = vi.fn();
      const { utils } = await renderSchematic(GROUPED, {
        edges: LINE,
        onSelectionChange,
      });
      await utils.findByText("Pump");
      fireEvent.contextMenu(node(utils, "n1"));
      await utils.findByRole("menuitem", { name: /^Ungroup/, hidden: true });
      expect(lastSelected(onSelectionChange)).toEqual(["e", "g", "n1", "n2"]);
      expect(
        utils.queryByRole("menuitem", { name: /^Select connected/, hidden: true }),
      ).toBeNull();
    });
  });

  it("should give a tee a grip that moves it", async () => {
    const { utils } = await renderSchematic([
      {
        key: "j",
        position: { x: 0, y: 0 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "cross_junction" },
        },
      },
    ]);
    await waitFor(() => {
      const node = utils.container.querySelector('.react-flow__node[data-id="j"]');
      expect(node?.querySelector(".pluto-tee.pluto-drag-handle")).not.toBeNull();
    });
  });

  it("should mark only the ports that hold a pipe as occupied", async () => {
    const { utils } = await renderSchematic(
      [
        { key: "a", position: { x: 0, y: 0 }, config: { variant: "tank" } },
        { key: "b", position: { x: 300, y: 0 }, config: { variant: "tank" } },
      ],
      {
        edges: [
          {
            key: "e",
            source: { node: "a", param: "1" },
            target: { node: "b", param: "1" },
            config: { variant: "pipe" },
          },
        ],
      },
    );
    const port = (node: string, param: string): Element | null =>
      utils.container.querySelector(
        `.react-flow__node[data-id="${node}"] .react-flow__handle[data-handleid="${param}"]`,
      );
    await waitFor(() => {
      expect(port("a", "1")?.classList.contains("pluto-handle--occupied")).toBe(true);
      expect(port("b", "1")?.classList.contains("pluto-handle--occupied")).toBe(true);
      expect(port("a", "2")?.classList.contains("pluto-handle--occupied")).toBe(false);
    });
  });

  // Every symbol reads what its ports hold, so a change in bends alone, as on each
  // frame of a drag, must not render the symbols again.
  it("should keep what the ports hold while a pipe's bends change", async () => {
    const held: ReadonlyMap<string, Schematic.Node.Handle.Held>[] = [];
    const Probe = (): null => {
      const h = Schematic.Node.Handle.useHeld("a");
      useEffect(() => {
        held.push(h);
      });
      return null;
    };
    const { key, utils } = await renderSchematic(
      [
        { key: "a", position: { x: 0, y: 0 }, config: { variant: "tank" } },
        { key: "b", position: { x: 300, y: 0 }, config: { variant: "tank" } },
      ],
      {
        edges: [
          {
            key: "e",
            source: { node: "a", param: "1" },
            target: { node: "b", param: "1" },
            config: { variant: "pipe" },
          },
        ],
        children: <Probe />,
      },
    );
    await waitFor(() => expect(held.at(-1)?.get("1")?.tube?.width).toBe(10));
    const before = held.at(-1);
    const remote = createTestClient();
    await remote.schematics.retrieve({ key });
    await act(async () => {
      await remote.schematics.dispatch(key, [
        schematic.set({ path: ["edges", "e", "config", "bends"], value: [xy.ZERO] }),
        schematic.set({ path: ["nodes", "b", "zIndex"], value: 5 }),
      ]);
    });
    await waitFor(() => {
      const b = utils.container.querySelector<HTMLElement>(
        ".react-flow__node[data-id='b']",
      );
      expect(b?.style.zIndex).toBe("5");
    });
    expect(held.at(-1)).toBe(before);
    await act(async () => {
      await remote.schematics.dispatch(key, [
        schematic.set({ path: ["edges", "e", "config", "strokeWidth"], value: 4 }),
      ]);
    });
    await waitFor(() => expect(held.at(-1)?.get("1")?.tube?.width).toBe(20));
  });

  it("should open a tank wall where a pipe holds a port, but not where a wire does", async () => {
    const { utils } = await renderSchematic(
      [
        { key: "a", position: { x: 0, y: 0 }, config: { variant: "tank" } },
        { key: "b", position: { x: 300, y: 0 }, config: { variant: "tank" } },
      ],
      {
        edges: [
          {
            key: "p",
            source: { node: "a", param: "8" },
            target: { node: "b", param: "7" },
            config: { variant: "pipe" },
          },
          {
            key: "w",
            source: { node: "a", param: "1" },
            target: { node: "b", param: "1" },
            config: { variant: "electric" },
          },
        ],
      },
    );
    const curves = (node: string): number | undefined =>
      utils.container
        .querySelector(`.react-flow__node[data-id="${node}"] .pluto-nozzle__fillets`)
        ?.getAttribute("d")
        ?.match(/M/g)?.length;
    await waitFor(() => {
      expect(curves("a")).toBe(2);
      expect(curves("b")).toBe(2);
    });
  });

  // At stroke width 3, a tube is 14 wide with walls of 1.5, and a jacket adds a 3 px
  // gap and a 1.5 px wall on each side, to 23.
  it.each([
    { variant: "pipe" as const, walls: 14 - 1.5, bore: 14 - 2 * 1.5 },
    { variant: "hose" as const, walls: 14 - 1.5, bore: 14 - 2 * 1.5 },
    { variant: "jacketed" as const, walls: 23 - 1.5, bore: 14 - 2 * 1.5 },
  ])(
    "should open a tank wall across the bore of a $variant line",
    async ({ variant, walls, bore }) => {
      const { utils } = await renderSchematic(
        [
          { key: "a", position: { x: 0, y: 0 }, config: { variant: "tank" } },
          { key: "b", position: { x: 300, y: 0 }, config: { variant: "tank" } },
        ],
        {
          edges: [
            {
              key: "p",
              source: { node: "a", param: "8" },
              target: { node: "b", param: "7" },
              config: { variant, strokeWidth: 3 },
            },
          ],
        },
      );
      const tank = (): Element | null =>
        utils.container.querySelector(`.react-flow__node[data-id="a"]`);
      /** spread returns how far apart the points of a path sit across the pipe. */
      const spread = (d: string | null | undefined): number => {
        const ys = [...(d ?? "").matchAll(/(-?[\d.]+),(-?[\d.]+)/g)].map(([, , y]) =>
          Number(y),
        );
        return Math.max(...ys) - Math.min(...ys);
      };
      await waitFor(() => {
        const fillets = tank()?.querySelector(".pluto-nozzle__fillets");
        const starts = (fillets?.getAttribute("d") ?? "")
          .split("M")
          .filter((part) => part !== "")
          .map((part) => `M${part.split("Q")[0]}`)
          .join("");
        // Each fillet leaves the middle of an outer pipe wall, and the wall opens
        // across the bore alone.
        expect(spread(starts)).toBeCloseTo(walls, 1);
        const cover = tank()?.querySelector(".pluto-nozzle__ground path");
        expect(spread(cover?.getAttribute("d"))).toBeCloseTo(bore, 1);
      });
    },
  );

  it("should draw the name of a symbol node", async () => {
    const { utils } = await renderSchematic(
      [
        {
          key: "n1",
          name: "Heater",
          position: { x: 0, y: 0 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "valve" },
          },
        },
      ],
      { registry: symbolNode.REGISTRY },
    );
    expect(await utils.findByText("Heater")).toBeDefined();
  });

  it("should close the tooltip of a symbol over its control icon", async () => {
    const [command, state] = await client.channels.create(
      [id.create(), id.create()].map((name) => ({
        name,
        dataType: DataType.UINT8,
        virtual: true,
      })),
    );
    const { utils } = await renderSchematic(
      [
        {
          key: "v1",
          position: xy.ZERO,
          config: {
            variant: "setpoint",
            commandChannel: command.key,
            stateChannel: state.key,
          },
        },
      ],
      { editable: false, lens: "controls", registry: STALE_REGISTRY },
    );
    const symbol = await waitFor(() => {
      const el = utils.container.querySelector<HTMLElement>(".pluto-setpoint");
      if (el == null) throw new Error("no symbol yet");
      return el;
    });
    await userEvent.hover(symbol);
    await utils.findByText(command.name, undefined, { timeout: 3000 });
    const icon = utils.container.querySelector<HTMLElement>(".pluto-control-icon");
    if (icon == null) throw new Error("no control icon");
    await userEvent.hover(icon);
    await waitFor(() => expect(utils.queryByText(command.name)).toBeNull());
  });

  it.each([
    ["off", false, "all"],
    ["on", true, "none"],
  ])(
    "should give a part with a click pointer events %s edit mode",
    async (_, editable, pointerEvents) => {
      const symbol = await client.schematics.symbols.create({
        name: `Lamp ${id.create()}`,
        data: {
          drawing: {
            type: "svg",
            markup:
              '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">' +
              '<rect class="lamp" width="10" height="10" /></svg>',
          },
          parts: [{ key: "lamp", name: "Lamp", selectors: [".lamp"] }],
          states: [{ type: "number", key: "level", name: "Level" }],
          commands: [
            {
              key: "on",
              name: "On",
              state: "level",
              value: { type: "fixed", value: 1 },
            },
          ],
          interactions: [{ type: "fire", key: "lamp", part: "lamp", command: "on" }],
        },
      });
      const { utils } = await renderSchematic(
        [
          {
            key: "l1",
            position: xy.ZERO,
            config: {
              variant: "symbol",
              spec: { type: "custom", key: symbol.key },
              states: [{ key: "level", source: { type: "local", value: 0 } }],
            },
          },
        ],
        { editable, registry: symbolNode.REGISTRY },
      );
      const lamp = await waitFor(() => {
        const el = utils.container.querySelector(".pluto-symbol__part--clickable");
        if (el == null) throw new Error("no clickable part yet");
        return el;
      });
      expect(getComputedStyle(lamp).pointerEvents).toBe(pointerEvents);
    },
  );

  // Renders a valve whose state matches no command, in view mode. Its tooltip gives the
  // stale timeout.
  const renderValve = async () => {
    const { utils } = await renderSchematic(
      [
        {
          key: "v1",
          position: xy.ZERO,
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "valve" },
            states: [
              {
                key: "active",
                source: { type: "local", value: 3 },
                match: { type: "exact" },
              },
            ],
          },
        },
      ],
      { editable: false, registry: symbolNode.REGISTRY },
    );
    return { utils, button: await utils.findByRole("button") };
  };

  // A pointer that rests on a symbol while the schematic leaves edit mode moves with no
  // enter before it.
  it("should show the tooltip for a pointer that already rests on a symbol", async () => {
    const { utils, button } = await renderValve();
    fireEvent.mouseMove(button);
    await utils.findByText("Stale timeout", undefined, { timeout: 3000 });
  });

  it("should start the tooltip of a symbol with the reason it has no data", async () => {
    const { key, name } = await client.channels.create({
      name: `position_${id.create()}`,
      dataType: DataType.UINT8,
      virtual: true,
    });
    const { utils } = await renderSchematic(
      [
        {
          key: "v1",
          position: xy.ZERO,
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "valve" },
            states: [{ key: "active", source: { type: "channel", key } }],
          },
        },
      ],
      {
        editable: false,
        registry: { ...symbolNode.REGISTRY, ...STUB_SAMPLE_REGISTRY },
      },
    );
    await utils.findByRole("img", { name: "Unknown" }, { timeout: 3000 });
    const node = utils.container.querySelector(".react-flow__node");
    assertDefined(node);
    await userEvent.hover(node);
    // The Core of this spec is not connected, which is the reason for every symbol.
    const tooltip = await utils.findByRole("tooltip", {}, { timeout: 3000 });
    await waitFor(() => expect(tooltip.textContent).toMatch(/^CoreDisconnected/));
    await waitFor(() => expect(tooltip.textContent).toContain(name));
    expect(tooltip.textContent).toContain("Stale timeout");
  });

  it.each([
    ["alone", CONNECTED, /^Deleted channelPick another channel\.$/],
    // The connection is then the one reason, and it does not name the channel.
    [
      "under a lost connection",
      connection.DEFAULT_STATUS,
      /^CoreDisconnected.*Deleted channelStale timeout/,
    ],
  ])(
    "should say %s in the tooltip that the channel was deleted",
    async (_, connectionStatus, text) => {
      const { key } = await client.channels.create({
        name: `gone_${id.create()}`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      await client.channels.delete(key);
      const { utils } = await renderSchematic(
        [
          {
            key: "v1",
            position: xy.ZERO,
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              states: [{ key: "active", source: { type: "channel", key } }],
            },
          },
        ],
        {
          editable: false,
          registry: { ...symbolNode.REGISTRY, ...STUB_SAMPLE_REGISTRY },
          connectionStatus,
        },
      );
      await utils.findByRole("img", { name: "Deleted channel" }, { timeout: 3000 });
      const node = utils.container.querySelector(".react-flow__node");
      assertDefined(node);
      await userEvent.hover(node);
      const tooltip = await utils.findByRole("tooltip", {}, { timeout: 3000 });
      await waitFor(() => expect(tooltip.textContent).toMatch(text), { timeout: 5000 });
    },
  );

  it.each([
    ["button", "button"],
    ["setpoint", "textbox"],
  ] as const)(
    "should say over a grayed out %s that it has no channel",
    async (variant, role) => {
      const { utils } = await renderSchematic(
        [{ key: "c1", name: "Abort", position: xy.ZERO, config: { variant } }],
        {
          editable: false,
          registry: {
            ...button.REGISTRY,
            ...stateIndicator.REGISTRY,
            ...STALE_REGISTRY,
          },
        },
      );
      const control = await utils.findByRole(role);
      expect(control.closest(".lyra--disabled")).not.toBeNull();
      await userEvent.hover(control);
      const tooltip = await utils.findByRole("tooltip", {}, { timeout: 3000 });
      const reason = await within(tooltip).findByText("No channel set");
      expect(reason.querySelector(".lyra-icon--none")).not.toBeNull();
      expect(reason.closest(".lyra--status-warning")).toBeNull();
    },
  );

  // Hovers the valve until its tooltip shows, and clicks it to open its command menu.
  const openValveMenu = async () => {
    const { utils, button } = await renderValve();
    await userEvent.hover(button);
    await utils.findByText("Stale timeout", undefined, { timeout: 3000 });
    fireEvent.click(button);
    const close = await utils.findByRole("menuitem", { name: "Close", hidden: true });
    return { utils, button, close };
  };

  it("should hide the tooltip while a node shows its command menu", async () => {
    const { utils, close } = await openValveMenu();
    expect(utils.queryByText("Stale timeout")).toBeNull();
    fireEvent.click(close);
    await utils.findByText("Stale timeout", undefined, { timeout: 3000 });
  });

  it("should keep the tooltip hidden after a pick off the node", async () => {
    const { utils, button, close } = await openValveMenu();
    await userEvent.click(close);
    expect(utils.queryByText("Stale timeout")).toBeNull();
    await userEvent.hover(button);
    await utils.findByText("Stale timeout", undefined, { timeout: 3000 });
  });
});
