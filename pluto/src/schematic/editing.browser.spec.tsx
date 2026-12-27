// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic, type Synnax } from "@synnaxlabs/client";
import {
  createRequestHold,
  createTestClient,
  requestsTo,
  spyOnSend,
} from "@synnaxlabs/client/testutil";
import type { Middleware } from "@synnaxlabs/freighter";
import { CSS as LyraCSS } from "@synnaxlabs/lyra/css";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { height } from "@synnaxlabs/lyra/styletest";
import { createRenderCounter } from "@synnaxlabs/lyra/testutil";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  box,
  color,
  type direction,
  type location,
  scale as xScale,
  sleep,
  TimeSpan,
  uuid,
  xy,
} from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useEffect, useState } from "react";
import { assert, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import type { aether } from "@/aether/aether";
import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import { TestProvider } from "@/schematic/control/testutil";
import { PartsMenu, srgb } from "@/schematic/testutil";
import { Tube } from "@/schematic/tube";
import type { telem } from "@/telem/aether";
import { createControl, type TestControl } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { backdrop } from "@/vis/backdrop/aether";
import { Diagram } from "@/vis/diagram";
import { diagram } from "@/vis/diagram/aether";
import { BINDINGS } from "@/vis/diagram/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

const client = createTestClient();

type NewNode = NonNullable<schematic.New["nodes"]>[number];
type NewEdge = NonNullable<schematic.New["edges"]>[number];

const valve = (
  key: string,
  position: xy.XY,
  orientation: location.Outer = "left",
): NewNode => ({
  key,
  position,
  config: { variant: "symbol", spec: { type: "builtin", name: "valve" }, orientation },
});

/** tank is a tank 120 px wide and 180 px tall with the nozzles it places. */
const tank = (
  key: string,
  position: xy.XY,
  nozzles: Record<string, schematic.Nozzle> = {},
): NewNode => ({
  key,
  position,
  config: { variant: "tank", dimensions: { width: 120, height: 180 }, nozzles },
});

/** part is a flame arrestor, a line part whose pipes run on under it. */
const part = (key: string, position: xy.XY): NewNode => ({
  key,
  position,
  config: {
    variant: "symbol",
    spec: { type: "builtin", name: "flame_arrestor" },
    orientation: "left",
  },
});

/** BOXES maps the agitators that the specs place to the box each keeps and where in
 * that box its mount, its only handle, sits, as a share of its size. */
const BOXES: Record<string, { width: number; height: number; at: xy.XY }> = {
  agitator: { width: 70.4, height: 68.8, at: { x: 0.5, y: 0.01 } },
  anchor_agitator: { width: 69.6, height: 69.6, at: { x: 0.5, y: 0.02 } },
  side_entry_agitator: { width: 69.6, height: 69.6, at: { x: 0.02, y: 0.5 } },
};

/** laid returns a length as the page lays it out, in steps of 1/64 px. */
const laid = (v: number): number => Math.floor(v * 64) / 64;

/** agitator is an agitator of the built-in with the name, whose mount sits at mount.
 * A node draws its box 1 px in from its position. */
const agitator = (key: string, mount: xy.XY, name: string = "agitator"): NewNode => {
  const { width, height, at } = BOXES[name];
  return {
    key,
    position: {
      x: mount.x - 1 - laid(width) * at.x,
      y: mount.y - 1 - laid(height) * at.y,
    },
    config: { variant: "symbol", spec: { type: "builtin", name }, orientation: "left" },
  };
};

/** junction is a tee's junction, centered on at. */
const junction = (key: string, at: xy.XY, name = "cross_junction"): NewNode => ({
  key,
  position: xy.translate(at, { x: -16, y: -16 }),
  config: {
    variant: "symbol",
    spec: { type: "builtin", name },
    orientation: "left",
  },
});

const pipe = (
  key: string,
  [sourceNode, sourceParam]: [string, string],
  [targetNode, targetParam]: [string, string],
  config: Partial<schematic.EdgeConfig> = {},
): NewEdge => ({
  key,
  source: { node: sourceNode, param: sourceParam },
  target: { node: targetNode, param: targetParam },
  config: { variant: "pipe", ...config },
});

const MOUSE = {
  pointerdown: "mousedown",
  pointermove: "mousemove",
  pointerup: "mouseup",
} as const;

interface Keys {
  altKey?: boolean;
  ctrlKey?: boolean;
  shiftKey?: boolean;
}

// Sends a pointer event to whatever is drawn at a point, then the mouse event a browser
// sends after it unless a handler prevents it.
const fire = (
  type: keyof typeof MOUSE,
  at: xy.XY,
  buttons: number,
  keys: Keys = {},
): void => {
  const target = document.elementFromPoint(at.x, at.y) ?? document.body;
  const init = {
    bubbles: true,
    cancelable: true,
    composed: true,
    clientX: at.x,
    clientY: at.y,
    button: 0,
    buttons,
    view: window,
    ...keys,
  };
  const event = new PointerEvent(type, {
    ...init,
    pointerId: 1,
    pointerType: "mouse",
    isPrimary: true,
  });
  target.dispatchEvent(event);
  if (!event.defaultPrevented) target.dispatchEvent(new MouseEvent(MOUSE[type], init));
};

const frame = async (): Promise<void> =>
  await new Promise((resolve) => requestAnimationFrame(() => resolve()));

const step = async (
  type: keyof typeof MOUSE,
  at: xy.XY,
  buttons: number,
  keys: Keys = {},
): Promise<void> =>
  await act(async () => {
    fire(type, at, buttons, keys);
    await frame();
  });

const STEPS = 8;

/** glide moves the pointer in even steps, so each frame sees the motion. */
const glide = async (
  from: xy.XY,
  to: xy.XY,
  buttons: number,
  keys: Keys = {},
): Promise<void> => {
  for (let i = 1; i <= STEPS; i++)
    await step(
      "pointermove",
      xy.translate(from, xy.scale(xy.sub(to, from), i / STEPS)),
      buttons,
      keys,
    );
};

const drag = async (from: xy.XY, to: xy.XY, keys: Keys = {}): Promise<void> => {
  await step("pointerdown", from, 1, keys);
  await glide(from, to, 1, keys);
  await step("pointerup", to, 0, keys);
};

/** pausedDrag drags with a stop halfway, longer than the window that joins moves. */
const pausedDrag = async (from: xy.XY, to: xy.XY, keys: Keys = {}): Promise<void> => {
  const half = xy.translate(from, xy.scale(xy.sub(to, from), 0.5));
  await step("pointerdown", from, 1, keys);
  await glide(from, half, 1, keys);
  await act(async () => await sleep.sleep(TimeSpan.milliseconds(600)));
  await glide(half, to, 1, keys);
  await step("pointerup", to, 0, keys);
};

const click = async (at: xy.XY): Promise<void> => {
  await step("pointerdown", at, 1);
  await step("pointerup", at, 0);
};

/** boxDrag drags out a selection box, which takes Alt in the zoom mode of the specs. */
const boxDrag = async (from: xy.XY, to: xy.XY): Promise<void> => {
  fireEvent.keyDown(document, { key: "Alt", code: "AltLeft" });
  await drag(from, to, { altKey: true });
  fireEvent.keyUp(document, { key: "Alt", code: "AltLeft" });
};

/** tap presses and lets go in place, then sends the click a browser sends after. */
const tap = async (at: xy.XY, keys: Keys = {}): Promise<void> => {
  await step("pointerdown", at, 1, keys);
  await step("pointerup", at, 0, keys);
  await act(async () => {
    const target = document.elementFromPoint(at.x, at.y) ?? document.body;
    target.dispatchEvent(
      new MouseEvent("click", {
        bubbles: true,
        cancelable: true,
        composed: true,
        clientX: at.x,
        clientY: at.y,
        button: 0,
        view: window,
        ...keys,
      }),
    );
    await frame();
  });
};

const rightClick = async (at: xy.XY): Promise<void> =>
  await act(async () => {
    fireEvent.contextMenu(document.elementFromPoint(at.x, at.y) ?? document.body, {
      clientX: at.x,
      clientY: at.y,
    });
    await frame();
  });

/** controlClick clicks with Control held, which the zoom mode takes as a fit. */
const controlClick = async (at: xy.XY): Promise<void> => {
  await step("pointermove", at, 0);
  fireEvent.keyDown(document, { key: "Control", code: "ControlLeft" });
  await tap(at, { ctrlKey: true });
  fireEvent.keyUp(document, { key: "Control", code: "ControlLeft" });
};

const press = async (key: string, keys: Keys = {}): Promise<void> =>
  await act(async () => {
    (document.activeElement ?? document.body).dispatchEvent(
      new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...keys }),
    );
    await frame();
  });

/** resizeTo checks the live measurement and returns its height on screen. */
const resizeTo = async (from: xy.XY, to: xy.XY, label: string): Promise<number> => {
  await step("pointerdown", from, 1);
  await glide(from, to, 1);
  const tip = screen.getByRole("tooltip");
  expect(tip.textContent).toBe(label);
  expect(getComputedStyle(tip).pointerEvents).toBe("none");
  const h = height(tip);
  expect(h).toBeGreaterThan(0);
  await step("pointerup", to, 0);
  expect(screen.queryByRole("tooltip")).toBeNull();
  return h;
};

const center = (el: Element): xy.XY => {
  const r = el.getBoundingClientRect();
  return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
};

/** grab returns a point on the resize control of node that no handle covers. */
const grab = (node: string, control: string): xy.XY => {
  const el = query(
    `.react-flow__node[data-id="${node}"] .react-flow__resize-control.${control}`,
  );
  const r = el.getBoundingClientRect();
  const along = r.width > r.height;
  for (let t = 0.1; t < 0.95; t += 0.05) {
    const p = {
      x: Math.round(along ? r.x + r.width * t : r.x + r.width / 2),
      y: Math.round(along ? r.y + r.height / 2 : r.y + r.height * t),
    };
    if (document.elementFromPoint(p.x, p.y) === el) return p;
  }
  throw new Error(`no free point on ${control}`);
};

const query = (selector: string): Element => {
  const el = document.querySelector(selector);
  if (el == null) throw new Error(`the schematic drew nothing at ${selector}`);
  return el;
};

const port = (node: string, param: string): xy.XY =>
  center(query(`.react-flow__handle[data-nodeid="${node}"][data-handleid="${param}"]`));

const body = (node: string): xy.XY =>
  center(query(`.react-flow__node[data-id="${node}"]`));

/** pointsIn returns the points of a path on the screen. */
const pointsIn = (path: SVGPathElement): xy.XY[] => {
  const ctm = path.getScreenCTM();
  if (ctm == null) throw new Error("the path is not on the screen");
  const numbers = (path.getAttribute("d") ?? "").match(/-?[\d.]+/g)?.map(Number) ?? [];
  const points: xy.XY[] = [];
  for (let i = 0; i + 1 < numbers.length; i += 2) {
    const p = new DOMPoint(numbers[i], numbers[i + 1]).matrixTransform(ctm);
    points.push({ x: p.x, y: p.y });
  }
  return points;
};

/** pointsOf returns the points on the screen of a pipe's press zone. */
const pointsOf = (edge: string): xy.XY[] =>
  pointsIn(query(`.react-flow__edge[data-id="${edge}"] path`) as SVGPathElement);

const midpoint = (edge: string): xy.XY => {
  const [a, b] = pointsOf(edge);
  return xy.scale(xy.translate(a, b), 0.5);
};

/** toFlow converts a point on the screen to the coordinates of the diagram. */
const toFlow = (p: xy.XY): xy.XY => {
  const viewport = query(".react-flow__viewport") as HTMLElement;
  const m = new DOMMatrix(getComputedStyle(viewport).transform);
  const r = viewport.parentElement!.getBoundingClientRect();
  return { x: (p.x - r.left - m.e) / m.a, y: (p.y - r.top - m.f) / m.a };
};

const near = (a: xy.XY, b: xy.XY): boolean => xy.distance(a, b) < 1;

/** viewOf returns the transform of the view, which a fit changes. */
const viewOf = (): string => getComputedStyle(query(".react-flow__viewport")).transform;

// React Flow zooms ten times as far for the same pinch step on macOS.
const PINCH = navigator.userAgent.includes("Mac") ? 1 : 10;

/**
 * zoomOut zooms the view out around a point, as a pinch does. The view opens fitted, so
 * a fit after it moves the view.
 * @returns the transform of the view after the zoom.
 */
const zoomOut = async (at: xy.XY, deltaY = 100): Promise<string> => {
  const before = viewOf();
  await act(async () => {
    (document.elementFromPoint(at.x, at.y) ?? document.body).dispatchEvent(
      new WheelEvent("wheel", {
        bubbles: true,
        cancelable: true,
        clientX: at.x,
        clientY: at.y,
        deltaY: deltaY * PINCH,
        ctrlKey: true,
      }),
    );
  });
  await waitFor(() => expect(viewOf()).not.toEqual(before));
  return viewOf();
};

/** selectedKeys returns the keys of the selected symbols and lines, sorted. */
const selectedKeys = (): string[] =>
  [
    ...document.querySelectorAll(
      ".react-flow__node.selected, .react-flow__edge.selected",
    ),
  ]
    .map((el) => el.getAttribute("data-id") ?? "")
    .sort();

/**
 * boxSelect drags a box from past last to past first, so it selects both and what lies
 * between them. It checks that selected is then the selection, and that the box covers
 * first.
 */
const boxSelect = async (
  first: string,
  last: string = first,
  selected: string[] = first === last ? [first] : [first, last],
): Promise<void> => {
  const a = query(`.react-flow__node[data-id="${first}"]`).getBoundingClientRect();
  const b = query(`.react-flow__node[data-id="${last}"]`).getBoundingClientRect();
  await boxDrag(
    { x: b.right + 30, y: b.bottom + 30 },
    { x: a.left - 30, y: a.top - 30 },
  );
  await waitFor(() => expect(selectedKeys()).toEqual(selected));
  query(".react-flow__nodesselection-rect");
  const at = body(first);
  const caught =
    document.elementFromPoint(at.x, at.y)?.closest(".react-flow__nodesselection") !=
    null;
  // A box around one item lets a press through to the item.
  expect(caught).toBe(selected.length > 1);
};

/** pixels returns the red, green, and blue on screen at each point, in screen
 * pixels. */
const pixels = async (points: xy.XY[]): Promise<number[][]> => {
  const el = query(".react-flow");
  const r = el.getBoundingClientRect();
  const shot = await page.screenshot({ element: el, save: false });
  const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
  const image = await createImageBitmap(blob);
  const canvas = new OffscreenCanvas(image.width, image.height);
  const ctx = canvas.getContext("2d");
  if (ctx == null) throw new Error("no 2D canvas context");
  ctx.drawImage(image, 0, 0);
  const ratio = image.width / r.width;
  return points.map((p) => {
    const x = Math.floor((p.x - r.x) * ratio);
    const y = Math.floor((p.y - r.y) * ratio);
    if (x < 0 || y < 0 || x >= image.width || y >= image.height)
      throw new Error(`${x},${y} is off the schematic`);
    return [...ctx.getImageData(x, y, 1, 1).data].slice(0, 3);
  });
};

const CORNER = Schematic.Edge.Segmented.CORNER_ATTRIBUTE;

interface Rendered {
  key: string;
  stored: () => Promise<schematic.Schematic>;
  undo: () => void;
  redo: () => void;
  /** Adds a symbol with no position, as a click in the symbol list does. */
  add: () => Promise<void>;
  /** Drags the items from outside the schematic and drops them at a point. */
  haul: (items: Haul.Item[], at: xy.XY) => Promise<void>;
  /** Drags the channels from outside the schematic and drops them at a point. */
  drop: (channels: number[], at: xy.XY) => Promise<void>;
  /** Starts a drag of the channels from outside the schematic, with no drop. */
  drag: (channels: number[]) => Promise<void>;
  onSelectionChange: ReturnType<
    typeof vi.fn<NonNullable<Schematic.SchematicProps["onSelectionChange"]>>
  >;
  edit: () => void;
  order: (step: Schematic.Order.Step) => Promise<void>;
  flip: (dir: direction.Direction) => Promise<void>;
  /** change changes the selection to a built-in, as Change symbol does. */
  change: (name: string) => Promise<void>;
  /** hovered returns the node under the pointer, which the arrange keys hold still. */
  hovered: () => string | null;
}

interface Arrange {
  order: (step: Schematic.Order.Step) => void;
  flip: (dir: direction.Direction) => void;
  /** change changes the symbols to a built-in, as Change symbol does. */
  change: (name: string) => void;
  hovered: () => string | null;
}

interface RenderOptions {
  listed?: string;
  accessory?: "jacket" | "coil" | "agitator";
  snap?: Diagram.snap.State;
  /** Whether the schematic is in edit mode. Defaults to true. */
  editable?: boolean;
  /** The client that the schematic renders with. Defaults to the spec's client. */
  viewer?: Synnax;
  /** The theme whose colors the schematic draws in. Without one, the drawing has no
   * theme colors. */
  theme?: Theming.ThemeSpec;
  /** Who has control of the channels. Without one, the schematic has no controller. */
  control?: TestControl;
  /** Worker components that take the place of the usual ones. */
  registry?: aether.ComponentRegistry;
  /** Records what the workers draw on the canvas. */
  recorder?: canvasTest.Recorder;
  /** The sources of live data. Without one, no channel has a value. */
  telemFactories?: telem.Factory[];
}

const renderSchematic = async (
  nodes: NewNode[],
  edges: NewEdge[] = [],
  selected: string[] = [],
  {
    snap = { disabled: true, mode: "partner" },
    editable = true,
    viewer = client,
    theme,
    listed = "valve",
    accessory,
    control,
    registry,
    recorder = canvasTest.record(),
    telemFactories = [],
  }: RenderOptions = {},
): Promise<Rendered> => {
  const project = await client.projects.create({ name: `project_${uuid.create()}` });
  const { key } = await client.schematics.create({
    project: project.key,
    name: "schematic",
    nodes,
    edges,
  });
  const wrapper = await createAsyncSynnaxWrapper({
    client: viewer,
    additionalRegistry: {
      ...diagram.REGISTRY,
      ...backdrop.REGISTRY,
      ...symbolNode.REGISTRY,
      ...value.REGISTRY,
      ...scale.REGISTRY,
      ...stateIndicator.REGISTRY,
      ...stringValue.REGISTRY,
      ...setpoint.REGISTRY,
      ...control?.registry,
      ...registry,
    },
    renderContext: recorder,
    telemFactories,
    controlled: control == null,
  });
  const Undo = (): ReactElement => {
    const { undo } = Schematic.useUndo();
    const { redo } = Schematic.useRedo();
    return (
      <>
        <button
          type="button"
          onClick={redo}
          style={{ position: "fixed", bottom: 0, left: 135 }}
        >
          Redo
        </button>
        <button type="button" onClick={undo} style={{ position: "fixed", bottom: 0 }}>
          Undo
        </button>
      </>
    );
  };
  const arrange: { current: Arrange | null } = { current: null };
  // Exposes the order and flip hooks and the hovered node, which work only inside the
  // schematic.
  const ArrangeCapture = ({ keys }: { keys: string[] }): null => {
    const order = Schematic.useOrder();
    const flip = Schematic.useFlip();
    const changeSymbol = Schematic.useChangeSymbol();
    const { hoveredNode } = Diagram.useContext();
    useEffect(() => {
      arrange.current = {
        order: (step) => order(keys, step),
        flip: (dir) => flip(keys, dir),
        change: (name) =>
          changeSymbol(
            keys.map((key) => ({
              key,
              input: { variant: "symbol", spec: { type: "builtin", name } },
            })),
          ),
        hovered: hoveredNode,
      };
    });
    return null;
  };
  const arranged = async (run: (a: Arrange) => void): Promise<void> =>
    await act(async () => {
      if (arrange.current == null) throw new Error("the schematic is not drawn");
      run(arrange.current);
    });
  const Accessory = (): ReactElement => {
    const { add } = Schematic.useAccessories("t");
    return (
      <button
        type="button"
        onClick={() => add(accessory!)}
        style={{ position: "fixed", bottom: 0, right: 0 }}
      >
        Add part
      </button>
    );
  };
  const Add = (): ReactElement => {
    const addNode = Schematic.useAddNode();
    const handleClick = () =>
      addNode({
        key: uuid.create(),
        config: { variant: "symbol", spec: { type: "builtin", name: listed } },
      });
    return (
      <button
        type="button"
        onClick={handleClick}
        style={{ position: "fixed", bottom: 0, right: 0 }}
      >
        Add part
      </button>
    );
  };
  // The source reads the channels to haul when the drag starts.
  let hauled: Haul.Item[] = [];
  const Source = (): ReactElement => {
    const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
    return (
      <div
        draggable
        aria-label="Channels"
        onDragStart={(event) => startDrag({ event, items: hauled, preview: null })}
        onDragEnd={onDragEnd}
        style={{ position: "fixed", bottom: 0, left: 100, width: 10, height: 10 }}
      />
    );
  };
  const onSelectionChange =
    vi.fn<NonNullable<Schematic.SchematicProps["onSelectionChange"]>>();
  const View = (): ReactElement => {
    const [keys, setKeys] = useState(selected);
    const [edit, setEdit] = useState(editable);
    const [snapState, setSnapState] = useState(snap);
    const handleSelectionChange: NonNullable<
      Schematic.SchematicProps["onSelectionChange"]
    > = (next, options) => {
      setKeys(next);
      onSelectionChange(next, options);
    };
    return (
      <Shortcut.Provider bindings={BINDINGS} os="Windows">
        <Errors.SuspenseBoundary loading={null}>
          <Schematic.Suspended schematicKey={key}>
            <Undo />
            {accessory == null ? <Add /> : <Accessory />}
            <button
              type="button"
              onClick={() => setEdit((e) => !e)}
              style={{ position: "fixed", bottom: 0, left: 80 }}
            >
              Edit
            </button>
            <Schematic.Schematic
              editable={edit}
              visible
              onEditableChange={() => {}}
              viewportMode="zoom"
              onViewportModeChange={() => {}}
              selected={keys}
              onSelectionChange={handleSelectionChange}
              snap={snapState}
              onSnapChange={setSnapState}
              menu={<PartsMenu />}
            >
              <ArrangeCapture keys={keys} />
            </Schematic.Schematic>
          </Schematic.Suspended>
        </Errors.SuspenseBoundary>
      </Shortcut.Provider>
    );
  };
  const container = document.createElement("div");
  container.style.cssText =
    "position: fixed; left: 0; top: 0; width: 1000px; height: 600px";
  document.body.appendChild(container);
  await act(async () => {
    const view =
      control == null ? (
        <View />
      ) : (
        <TestProvider editable={editable}>
          <View />
        </TestProvider>
      );
    render(
      <Haul.Provider>
        <Source />
        {theme == null ? (
          view
        ) : (
          <Theming.Provider theme={theme} el={container}>
            {view}
          </Theming.Provider>
        )}
      </Haul.Provider>,
      { wrapper, container },
    );
  });
  await waitFor(() => {
    for (const n of nodes) {
      const { variant } = n.config;
      // A group box and a line draw no ports, a tank draws its nozzles, and an
      // agitator draws only its mount.
      const nozzles = variant === "tank" ? Object.keys(n.config.nozzles ?? {}) : [];
      const { spec } = n.config as { spec?: schematic.symbol.Ref };
      const mounted =
        spec != null && Schematic.Node.definitionOf(spec)?.mounted === true;
      if (variant === Schematic.Node.GroupBox.VARIANT || variant === "line")
        query(`.react-flow__node[data-id="${n.key}"]`);
      else
        expect(port(n.key, mounted ? "4" : (nozzles[0] ?? "1")).x).toBeGreaterThan(0);
    }
    for (const e of edges) expect(pointsOf(e.key).length).toBeGreaterThan(1);
  });
  // Lines lay out a frame after the symbols they join.
  await act(async () => {
    await frame();
    await frame();
  });
  const haul = async (items: Haul.Item[], at: xy.XY): Promise<void> => {
    hauled = items;
    const target = document.elementFromPoint(at.x, at.y) ?? document.body;
    const dataTransfer = new DataTransfer();
    const pointer = { clientX: at.x, clientY: at.y, dataTransfer };
    await act(async () => {
      fireEvent.dragStart(screen.getByLabelText("Channels"), { dataTransfer });
      fireEvent.dragOver(target, pointer);
      fireEvent.drop(target, pointer);
      await frame();
    });
  };
  return {
    key,
    stored: async () => await client.schematics.retrieve({ key }),
    undo: () => fireEvent.click(screen.getByText("Undo")),
    redo: () => fireEvent.click(screen.getByText("Redo")),
    add: async () =>
      await act(async () => {
        fireEvent.click(screen.getByText("Add part"));
        await frame();
      }),
    haul,
    drop: async (channels, at) =>
      await haul(
        channels.map((key) => Channel.createHaulItem(key)),
        at,
      ),
    drag: async (channels) => {
      hauled = channels.map((key) => Channel.createHaulItem(key));
      await act(async () => {
        fireEvent.dragStart(screen.getByLabelText("Channels"), {
          dataTransfer: new DataTransfer(),
        });
        await frame();
      });
    },
    onSelectionChange,
    edit: () => fireEvent.click(screen.getByText("Edit")),
    order: async (step) => await arranged((a) => a.order(step)),
    flip: async (dir) => await arranged((a) => a.flip(dir)),
    change: async (name) => await arranged((a) => a.change(name)),
    hovered: () => {
      if (arrange.current == null) throw new Error("the schematic is not drawn");
      return arrange.current.hovered();
    },
  };
};

/**
 * countDraws counts how often each symbol and each line draws again.
 * @returns a function that gives the draws of each key since its last call.
 */
const countDraws = (): (() => Record<string, number>) => {
  const { Counted, counts, reset } = createRenderCounter();
  const symbol = Schematic.Node.resolveSpec("symbol");
  const line = Schematic.Edge.resolveSpec("pipe");
  const { Node } = symbol;
  const { Edge } = line;
  vi.spyOn(symbol, "Node").mockImplementation((props) => (
    <Counted id={props.nodeKey}>
      <Node {...props} />
    </Counted>
  ));
  vi.spyOn(line, "Edge").mockImplementation((props) => (
    <Counted id={props.edgeKey}>
      <Edge {...props} />
    </Counted>
  ));
  onTestFinished(() => void vi.restoreAllMocks());
  return () => {
    const drawn = Object.fromEntries(counts);
    reset();
    return drawn;
  };
};

const ends = (edges: schematic.Edge[]): string[] =>
  edges
    .map((e) => `${e.source.node}:${e.source.param}>${e.target.node}:${e.target.param}`)
    .sort();

/** junctionOf returns the one new junction of a schematic. */
const junctionOf = (nodes: schematic.Node[]): schematic.Node => {
  const junctions = nodes.filter((n) => !["a", "b", "c"].includes(n.key));
  expect(junctions).toHaveLength(1);
  return junctions[0];
};

/**
 * tee returns the ports the pipes of a schematic join to its one new junction, or
 * throws when the pipes do not all meet there.
 */
const tee = (nodes: schematic.Node[], edges: schematic.Edge[]): string[] => {
  const { key } = junctionOf(nodes);
  return edges
    .map((e) => {
      if (e.source.node === key) return `${e.target.node}:${e.target.param}`;
      if (e.target.node === key) return `${e.source.node}:${e.source.param}`;
      throw new Error(`pipe ${e.key} does not meet the junction`);
    })
    .sort();
};

/** GROUPED holds a pipe from a to b that lies over the box of their group g. */
const GROUPED: NewNode[] = [
  { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
  { ...valve("a", { x: 100, y: 100 }), parent: "g" },
  { ...valve("b", { x: 300, y: 100 }), parent: "g" },
  valve("d", { x: 300, y: 300 }),
];

/** FRAME is a frame symbol around a and b, whose middle takes no press. */
const FRAME: NewNode = {
  key: "f",
  position: { x: 60, y: 40 },
  config: { variant: "box", dimensions: { width: 700, height: 180 } },
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("what draws again", () => {
    const renderCounted = async (options?: RenderOptions) => {
      const drawn = countDraws();
      // A part has no state, so no late answer from the Core draws it again.
      const view = await renderSchematic(
        [
          part("a", { x: 100, y: 100 }),
          part("b", { x: 300, y: 100 }),
          part("c", { x: 100, y: 300 }),
          part("d", { x: 300, y: 300 }),
        ],
        [pipe("ab", ["a", "2"], ["b", "1"]), pipe("cd", ["c", "2"], ["d", "1"])],
        [],
        options,
      );
      drawn();
      return { ...view, drawn };
    };

    it("should draw only the line of a symbol, once a frame, while a drag moves it", async () => {
      const { drawn } = await renderCounted();
      const from = body("a");
      const started = xy.translate(from, { x: 0, y: -20 });
      const to = xy.translate(from, { x: 0, y: -60 });
      await step("pointerdown", from, 1);
      await glide(from, started, 1);
      drawn();
      await glide(started, to, 1);
      expect(drawn()).toEqual({ ab: STEPS });
      expect(body("a").y).toBeLessThan(started.y);
      await step("pointerup", to, 0);
    });

    it("should draw nothing while the pointer crosses the symbols", async () => {
      const { drawn, hovered } = await renderCounted({ editable: false });
      for (const key of ["a", "b"]) {
        await userEvent.hover(query(`.react-flow__node[data-id="${key}"]`));
        await waitFor(() => expect(hovered()).toBe(key));
      }
      expect(drawn()).toEqual({});
    });

    it("should draw only the symbol that a click selects", async () => {
      const { drawn } = await renderCounted();
      await tap(body("a"));
      expect(Object.keys(drawn())).toEqual(["a"]);
    });

    it("should draw only what a new group holds", async () => {
      const { drawn } = await renderCounted();
      await boxSelect("a", "b", ["a", "ab", "b"]);
      drawn();
      await press("g", { ctrlKey: true });
      await waitFor(() => expect(selectedKeys()).toHaveLength(4));
      expect(Object.keys(drawn()).sort()).toEqual(["a", "ab", "b"]);
    });
  });

  describe("pen", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 500, y: 300 })];

    it("should draw a pipe through the bends a person places and finish on a port", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(bend)))).toBe(true);
      });
    });

    it("should take back the last bend on Backspace", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const first = xy.translate(from, { x: 150, y: 0 });
      const second = xy.translate(first, { x: 0, y: 100 });
      await drag(from, first);
      await glide(first, second, 0);
      await click(second);
      await press("Backspace");
      await glide(second, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(first)))).toBe(true);
        expect(edges[0].config.bends.some((b) => near(b, toFlow(second)))).toBe(false);
      });
    });

    it("should cancel the pipe on Escape", async () => {
      const s = await renderSchematic(NODES);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).not.toBeNull();
      await press("Escape");
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
      await click(port("b", "1"));
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect((await s.stored()).edges).toEqual([]);
    });

    it("should leave keys typed into a text field to the field", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      const field = document.createElement("input");
      document.body.appendChild(field);
      field.focus();
      const prevented = [" ", "Backspace", "Escape"].map((key) => {
        const e = new KeyboardEvent("keydown", {
          key,
          bubbles: true,
          cancelable: true,
        });
        field.dispatchEvent(e);
        return e.defaultPrevented;
      });
      field.remove();
      expect(prevented).toEqual([false, false, false]);
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).not.toBeNull();
    });

    it("should end the pipe on a press outside the diagram", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      const outside = document.createElement("div");
      document.body.appendChild(outside);
      await act(async () => {
        outside.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true }));
        await frame();
      });
      outside.remove();
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
    });

    it("should end the pipe when the window loses focus", async () => {
      await renderSchematic(NODES);
      const from = port("a", "2");
      await drag(from, xy.translate(from, { x: 150, y: 0 }));
      await act(async () => {
        window.dispatchEvent(new FocusEvent("blur"));
        await frame();
      });
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
    });

    it("should flip which part of a bend comes first on Space", async () => {
      const draw = async (flip: boolean): Promise<xy.XY[]> => {
        const s = await renderSchematic(NODES);
        const from = port("a", "2");
        const first = xy.translate(from, { x: 100, y: 0 });
        const second = xy.translate(first, { x: 100, y: 120 });
        await drag(from, first);
        await glide(first, second, 0);
        if (flip) await press(" ");
        await click(second);
        await glide(second, port("b", "1"), 0);
        await click(port("b", "1"));
        let bends: xy.XY[] = [];
        await waitFor(async () => {
          const { edges } = await s.stored();
          expect(edges).toHaveLength(1);
          bends = edges[0].config.bends;
        });
        return bends;
      };
      const corner = (flip: boolean): ((b: xy.XY) => boolean) => {
        const first = toFlow(xy.translate(port("a", "2"), { x: 100, y: 0 }));
        const second = xy.translate(first, { x: 100, y: 120 });
        const at = flip ? { x: second.x, y: first.y } : { x: first.x, y: second.y };
        return (b) => near(b, at);
      };
      const down = await draw(false);
      expect(down.some(corner(false))).toBe(true);
      const across = await draw(true);
      expect(across.some(corner(true))).toBe(true);
    });

    describe("drawing a tee between two valves and a flowmeter", () => {
      const nodes: NewNode[] = [
        {
          key: "a",
          position: { x: 120, y: 98 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "ball_valve_pneumatic" },
            orientation: "top",
            mirrored: true,
          },
        },
        {
          key: "b",
          position: { x: 204, y: 156 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "ball_valve_pneumatic" },
            orientation: "left",
          },
        },
        {
          key: "c",
          position: { x: 144.1, y: 226 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name: "flowmeter_thermal_mass" },
            orientation: "top",
          },
        },
      ];
      const bend = (): xy.XY => ({ x: port("c", "2").x, y: port("b", "1").y });
      const forming = () => document.querySelector(`.${CSS.BM("tee", "forming")}`);

      it.each([
        { elbow: true, reverse: false },
        { elbow: true, reverse: true },
        { elbow: false, reverse: false },
        { elbow: false, reverse: true },
      ])(
        "should connect three distinct sides in one edit (elbow $elbow, reversed $reverse)",
        async ({ elbow, reverse }) => {
          const meter: [string, string] = ["c", "2"];
          const valve: [string, string] = elbow ? ["b", "1"] : ["a", "2"];
          const edge = reverse ? pipe("e", valve, meter) : pipe("e", meter, valve);
          const s = await renderSchematic(nodes, [edge]);
          const from = elbow ? port("a", "2") : port("b", "1");
          const to = bend();
          await step("pointerdown", from, 1);
          if (reverse)
            // The last movement and release can arrive before the next paint.
            await act(async () => {
              fire("pointermove", to, 1);
              fire("pointerup", to, 0);
              await frame();
            });
          else {
            await glide(from, to, 1);
            expect(forming()).not.toBeNull();
            await step("pointerup", to, 0);
          }
          await waitFor(async () => {
            const d = await s.stored();
            expect(tee(d.nodes, d.edges)).toEqual(["a:2", "b:1", "c:2"]);
            const j = junctionOf(d.nodes);
            expect(
              d.edges
                .map((e) => (e.source.node === j.key ? e.source.param : e.target.param))
                .sort(),
            ).toEqual(["2", "3", "4"]);
            for (const e of d.edges) {
              expect(e.config.bends).toEqual([]);
              expect(pointsOf(e.key)).toHaveLength(2);
            }
          });
          await act(async () => {
            s.undo();
            await frame();
          });
          await waitFor(async () =>
            expect((await s.stored()).edges.map((e) => e.key)).toEqual(["e"]),
          );
        },
      );

      it.each([4, 6])(
        "should keep the elbow preview without saving bends for a meter shift of %i",
        async (dx) => {
          const s = await renderSchematic(
            nodes.map((n) =>
              n.key === "c" ? { ...n, position: { x: 144.1 + dx, y: 226 } } : n,
            ),
            [pipe("e", ["c", "2"], ["b", "1"], { strokeWidth: 2 })],
          );
          const from = port("a", "2");
          const to = bend();
          const branch = (): xy.XY[] => {
            const paths = document.querySelectorAll<SVGPathElement>(
              `.${CSS.B("lines")} path[stroke-width="10"]`,
            );
            for (const path of paths) {
              const m = path.getScreenCTM();
              assert(m != null);
              const at = (d: number) => path.getPointAtLength(d).matrixTransform(m);
              if (xy.distance(at(0), from) < 4)
                // The last pixel overlaps the other arm in one of the two draw orders.
                return [0, 0.25, 0.5, 0.75, 0.9].map((t) => at(t * (to.y - from.y)));
            }
            throw new Error("Missing pipe from the upper valve");
          };
          await step("pointerdown", from, 1);
          await glide(from, to, 1);
          expect(forming()).not.toBeNull();
          const preview = branch();
          await step("pointerup", to, 0);
          await waitFor(async () => {
            const { edges } = await s.stored();
            expect(edges).toHaveLength(3);
            const added = edges.find((e) => e.source.node === "a");
            assert(added != null);
            expect(added.config.bends).toEqual([]);
            if (dx === 4) expect(pointsOf(added.key)).toHaveLength(2);
            else expect(pointsOf(added.key).length).toBeGreaterThan(2);
            branch().forEach((p, i) =>
              expect(xy.distance(p, preview[i])).toBeLessThan(0.05),
            );
          });
        },
      );

      it("should keep both walls centered and square after moving the meter", async () => {
        const s = await renderSchematic(nodes, [
          pipe("e", ["c", "2"], ["b", "1"], { strokeWidth: 2 }),
        ]);
        const from = port("a", "2");
        const to = bend();
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        await step("pointerup", to, 0);
        await waitFor(async () => expect((await s.stored()).edges).toHaveLength(3));
        const start = toFlow(port("c", "2")).x;
        for (const dx of [1, -1, 5, -5, 10, 0]) {
          await act(async () => {
            await client.schematics.dispatch(
              s.key,
              schematic.setNodePosition({
                key: "c",
                position: { x: 144.1 + dx, y: 226 },
              }),
            );
          });
          await waitFor(() => {
            const meter = port("c", "2");
            expect(toFlow(meter).x).toBeCloseTo(start + dx, 1);
            for (const width of [10, 7]) {
              const paths = document.querySelectorAll<SVGPathElement>(
                `.${CSS.B("lines")} path[stroke-width="${width}"]`,
              );
              const aligned = Array.from(paths).some((path) => {
                const m = path.getScreenCTM();
                assert(m != null);
                return [0, path.getTotalLength()].some((d) => {
                  const at = path.getPointAtLength(d).matrixTransform(m);
                  const inside = path
                    .getPointAtLength(d === 0 ? 0.5 : d - 0.5)
                    .matrixTransform(m);
                  return (
                    xy.distance(at, meter) < 9 &&
                    Math.abs(at.x - meter.x) < 0.05 &&
                    Math.abs(at.x - inside.x) < 0.05
                  );
                });
              });
              expect(aligned).toBe(true);
            }
          });
        }
      });

      it("should dismiss a forming tee on Escape before release and allow a new drag", async () => {
        const s = await renderSchematic(nodes, [pipe("e", ["c", "2"], ["b", "1"])]);
        const from = port("a", "2");
        const to = bend();
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        expect(forming()).not.toBeNull();
        await press("Escape");
        expect(forming()).toBeNull();
        await step("pointermove", xy.translateX(to, 2), 1);
        await step("pointerup", to, 0);
        expect((await s.stored()).edges).toHaveLength(1);
        await drag(from, to);
        await waitFor(async () => expect((await s.stored()).edges).toHaveLength(3));
      });
    });

    it("should join a pipe in a tee where a drawing ends on it", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 600, y: 100 }),
          valve("c", { x: 330, y: 300 }, "top"),
        ],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = port("c", "1");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
      });
    });

    it("should branch a new pipe out of a pipe on an ⌥-drag", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 600, y: 100 }),
          valve("c", { x: 330, y: 300 }, "top"),
        ],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = midpoint("e");
      const bend = xy.translate(from, { x: 0, y: 80 });
      await drag(from, bend, { altKey: true });
      await glide(bend, port("c", "1"), 0);
      await click(port("c", "1"));
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
      });
    });

    it("should keep drawing a pipe when the view zooms", async () => {
      const s = await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 500, y: 300 }),
      ]);
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await zoomOut(bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]),
      );
    });

    describe("in the box around a selection", () => {
      const NODES = [
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 600, y: 100 }),
        valve("c", { x: 330, y: 300 }, "top"),
      ];
      const E = pipe("e", ["a", "2"], ["b", "1"]);

      it("should branch a new pipe out of a pipe on an ⌥-drag", async () => {
        const s = await renderSchematic(NODES, [E]);
        await boxSelect("a", "b", ["a", "b", "e"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should select a pipe on an ⌥-press that stays still", async () => {
        await renderSchematic(NODES, [E]);
        await boxSelect("a", "b", ["a", "b", "e"]);
        await tap(midpoint("e"), { altKey: true });
        expect(selectedKeys()).toEqual(["e"]);
      });

      it("should branch a pipe that lies over a group box on an ⌥-drag", async () => {
        const s = await renderSchematic(
          [...GROUPED, valve("c", { x: 600, y: 300 }, "top")],
          [E],
        );
        await boxSelect("a", "d", ["a", "b", "d", "e", "g"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          const rest = nodes.filter((n) => n.key !== "g" && n.key !== "d");
          expect(tee(rest, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should branch a pipe that lies inside a frame on an ⌥-drag", async () => {
        const s = await renderSchematic([FRAME, ...NODES], [E]);
        await boxSelect("a", "b", ["a", "b", "e", "f"]);
        const from = midpoint("e");
        const bend = xy.translate(from, { x: 0, y: 80 });
        await drag(from, bend, { altKey: true });
        await glide(bend, port("c", "1"), 0);
        await click(port("c", "1"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          const rest = nodes.filter((n) => n.key !== "f");
          expect(tee(rest, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });
    });

    it("should never join a branch to the pipe it leaves", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 600, y: 100 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      const from = midpoint("e");
      const bend = xy.translate(from, { x: 0, y: 80 });
      await drag(from, bend, { altKey: true });
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await press("Escape");
      await sleep.sleep(TimeSpan.milliseconds(300));
      const { nodes, edges } = await s.stored();
      expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b"]);
      expect(ends(edges)).toEqual(["a:2>b:1"]);
    });

    it("should mark a line invalid only where it crosses a symbol lines route around", async () => {
      await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        junction("j", { x: 260, y: 118 }),
        valve("m", { x: 400, y: 100 }),
      ]);
      const LINE = `.${CSS.B("lines")} path[stroke]`;
      const ERROR = `.${CSS.B("lines")} path[stroke="var(--pluto-error-z)"]`;
      const from = port("a", "2");
      const past = xy.translate(from, { x: 160, y: 0 });
      await step("pointerdown", from, 1);
      await glide(from, past, 1);
      expect(document.querySelector(LINE)).not.toBeNull();
      expect(document.querySelector(ERROR)).toBeNull();
      await glide(past, xy.translate(from, { x: 360, y: 0 }), 1);
      await waitFor(() => expect(document.querySelector(ERROR)).not.toBeNull());
    });

    it("should mark a line invalid where it runs through a line part", async () => {
      await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        part("f", { x: 300, y: 90 }),
      ]);
      const ERROR = `.${CSS.B("lines")} path[stroke="var(--pluto-error-z)"]`;
      const from = port("a", "2");
      const short = xy.translate(from, { x: 60, y: 0 });
      await step("pointerdown", from, 1);
      await glide(from, short, 1);
      expect(document.querySelector(ERROR)).toBeNull();
      await glide(short, xy.translate(from, { x: 360, y: 0 }), 1);
      await waitFor(() => expect(document.querySelector(ERROR)).not.toBeNull());
    });

    it("should set the end grip of a pipe back out of a line part it runs under", async () => {
      await renderSchematic(
        [valve("a", { x: 100, y: 100 }), part("f", { x: 300, y: 90 })],
        [pipe("e", ["a", "2"], ["f", "1"], { strokeWidth: 4 })],
        ["e"],
      );
      const grip = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="target"]`),
      );
      // The pipe ends at the part's handle, and its grip sits on the pipe outside the
      // part, even where the part draws past its node for a wide pipe.
      const end = pointsOf("e").at(-1)!;
      expect(xy.distance(end, port("f", "1"))).toBeLessThan(3);
      const drawn = query(`.react-flow__node[data-id="f"] svg`).getBoundingClientRect();
      const at = center(grip);
      expect(at.x).toBeLessThan(drawn.left);
      expect(Math.abs(at.y - end.y)).toBeLessThan(1);
    });

    const MOVED = [
      valve("a", { x: 100, y: 100 }),
      valve("b", { x: 500, y: 100 }),
      valve("c", { x: 500, y: 300 }),
    ];

    it("should move the end of a pipe from the port that holds it", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      await drag(port("b", "1"), port("c", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1"]),
      );
    });

    it("should move the end of a selected pipe from its grip", async () => {
      const s = await renderSchematic(
        MOVED,
        [pipe("e", ["a", "2"], ["b", "1"])],
        ["e"],
      );
      const grip = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="target"]`),
      );
      await drag(center(grip), port("c", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1"]),
      );
    });

    it("should slide the part of a pipe a plain drag starts on, and select it", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const from = midpoint("e");
      const to = xy.translate(from, { x: 0, y: 60 });
      await drag(from, to);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes).toHaveLength(3);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        const y = toFlow(to).y;
        expect(edges[0].config.bends.some((b) => Math.abs(b.y - y) < 1)).toBe(true);
      });
      expect(query(`.react-flow__edge[data-id="e"]`).classList).toContain("selected");
    });

    it("should take back a part slide with a pause in one undo step", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const before = (await s.stored()).edges[0].config.bends;
      const from = midpoint("e");
      const to = xy.translate(from, { x: 0, y: 60 });
      await pausedDrag(from, to);
      await waitFor(async () => {
        const y = toFlow(to).y;
        const { edges } = await s.stored();
        expect(edges[0].config.bends.some((b) => Math.abs(b.y - y) < 1)).toBe(true);
      });
      s.undo();
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toEqual(before),
      );
    });

    it("should join a pipe dropped on a port in use through a new tee 24 out", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const from = port("c", "1");
      const to = port("b", "1");
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(document.querySelector(`.${CSS.BM("tee", "forming")}`)).not.toBeNull();
      await step("pointerup", to, 0);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        const center = xy.translate(junctionOf(nodes).position, { x: 16, y: 16 });
        expect(Math.abs(xy.distance(center, toFlow(to)) - 24)).toBeLessThan(2);
      });
    });

    describe("where two handles of a symbol meet", () => {
      // b draws a valve with a third handle at the point of handle 1, and by default
      // the pipe e leaves b from handle 1. Handle 3 draws over handle 1, so a pointer
      // there hits handle 3.
      const renderTwin = async (
        edges: NewEdge[] = [pipe("e", ["b", "1"], ["a", "2"])],
        options: RenderOptions = {},
      ): Promise<Rendered> => {
        const data = Schematic.Node.BUILTINS.get("valve");
        const inlet = data?.handles.find((h) => h.key === "1");
        if (data == null || inlet == null) throw new Error("no built-in valve");
        const symbol = await client.schematics.symbols.create({
          name: `twin_${uuid.create()}`,
          data: { ...data, handles: [...data.handles, { ...inlet, key: "3" }] },
        });
        const twin: NewNode = {
          key: "b",
          position: { x: 500, y: 100 },
          config: {
            variant: "symbol",
            spec: { type: "custom", key: symbol.key },
            orientation: "left",
          },
        };
        return await renderSchematic(
          [valve("a", { x: 100, y: 100 }), twin, valve("c", { x: 500, y: 300 })],
          edges,
          [],
          options,
        );
      };

      /** renderStacked renders a stored pipe on each handle at the point for a viewer,
       * then turns on edit mode and waits for the tee. */
      const renderStacked = async (): Promise<Rendered> => {
        const s = await renderTwin(
          [pipe("e", ["b", "1"], ["a", "2"]), pipe("f", ["b", "3"], ["c", "1"])],
          { editable: false },
        );
        s.edit();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
        return s;
      };

      /** lit returns whether a port lights as a free target while a line is drawn. */
      const lit = (node: string, param: string): boolean =>
        query(".react-flow").classList.contains(CSS.BM("lines", "connecting")) &&
        !query(
          `.react-flow__handle[data-nodeid="${node}"][data-handleid="${param}"]`,
        ).classList.contains(CSS.BM("handle", "occupied"));

      it("should join a pipe dropped there through a new tee 24 out, and not light the point", async () => {
        const s = await renderTwin();
        const from = port("c", "1");
        const to = port("b", "3");
        await step("pointerdown", from, 1);
        await glide(from, to, 1);
        expect(lit("a", "1")).toBe(true);
        expect(lit("b", "1")).toBe(false);
        expect(lit("b", "3")).toBe(false);
        expect(document.querySelector(`.${CSS.BM("tee", "forming")}`)).not.toBeNull();
        await step("pointerup", to, 0);
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
          const center = xy.translate(junctionOf(nodes).position, { x: 16, y: 16 });
          expect(Math.abs(xy.distance(center, toFlow(to)) - 24)).toBeLessThan(2);
        });
      });

      it("should finish a drawn pipe there in a tee", async () => {
        const s = await renderTwin();
        const from = port("c", "1");
        const bend = xy.translate(from, { x: -150, y: 0 });
        await drag(from, bend);
        await glide(bend, port("b", "3"), 0);
        await click(port("b", "3"));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(tee(nodes, edges)).toEqual(["a:2", "b:1", "c:1"]);
        });
      });

      it("should move the end of the pipe that holds the point", async () => {
        const s = await renderTwin();
        await drag(port("b", "3"), port("c", "1"));
        await waitFor(async () =>
          expect(ends((await s.stored()).edges)).toEqual(["c:1>a:2"]),
        );
      });

      it("should put a tee where stored pipes end on both handles once a person edits", async () => {
        await renderStacked();
      });

      it("should move the end of the pipe a converted point keeps", async () => {
        const s = await renderStacked();
        await drag(port("b", "3"), port("a", "1"));
        await waitFor(async () => {
          const { edges } = await s.stored();
          const handles = edges.flatMap((e) => [e.source, e.target]);
          expect(handles).toContainEqual({ node: "a", param: "1" });
          expect(handles.filter((h) => h.node === "b")).toEqual([]);
        });
      });
    });

    it("should pull an end through the corners its line shows, not the stored ones", async () => {
      // b moved alone 30 down from where the corners were drawn, so its line slides the
      // 45° part: it shows one 130 long and 130 down, where the stored one is 100.
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 500, y: 230 }),
          valve("c", { x: 100, y: 0 }),
        ],
        [
          pipe("e", ["a", "2"], ["b", "1"], {
            bends: [
              { x: 300, y: 118 },
              { x: 400, y: 218 },
            ],
          }),
        ],
      );
      await drag(port("a", "2"), port("c", "2"));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(ends(edges)).toEqual(["c:2>b:1"]);
        const { bends } = edges[0].config;
        const slid = bends.findIndex(
          (b, i) =>
            i + 1 < bends.length && near(xy.sub(bends[i + 1], b), { x: 130, y: 130 }),
        );
        expect(slid).toBeGreaterThanOrEqual(0);
        expect(bends.some((b) => near(b, { x: 300, y: bends[slid].y }))).toBe(false);
      });
    });

    it("should put a pulled end back when let go on empty canvas", async () => {
      const s = await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const before = pointsOf("e");
      await drag(port("b", "1"), { x: 300, y: 450 });
      expect(document.querySelector(`.${CSS.BM("lines", "drawing")}`)).toBeNull();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]);
      expect(pointsOf("e")).toEqual(before);
    });

    it("should hide a tee that a pulled end leaves, and heal it on release", async () => {
      const s = await renderSchematic(
        [
          ...MOVED,
          valve("d", { x: 330, y: 400 }, "top"),
          junction("j", { x: 350, y: 300 }),
        ],
        [
          pipe("aj", ["a", "2"], ["j", "1"]),
          pipe("jb", ["j", "2"], ["b", "1"]),
          pipe("jc", ["j", "3"], ["c", "1"]),
        ],
        ["jc"],
      );
      const grip = center(
        await waitFor(() =>
          query(`[${Schematic.Edge.Segmented.END_ATTRIBUTE}="source"]`),
        ),
      );
      const to = port("d", "1");
      await step("pointerdown", grip, 1);
      await glide(grip, to, 1);
      expect(query(`.react-flow__node[data-id="j"] .pluto-tee`).classList).toContain(
        CSS.BM("tee", "heals"),
      );
      await step("pointerup", to, 0);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b", "c", "d"]);
        expect(ends(edges)).toEqual(["a:2>b:1", "d:1>c:1"]);
      });
    });

    it("should never turn another line at a tee while an end is pulled", async () => {
      // Both pipes hook back over the tee at (350, 300). p1 turns to the top first, so
      // p2 turns to the left.
      await renderSchematic(
        [
          valve("c", { x: 500, y: 182 }),
          valve("d", { x: 100, y: 100 }),
          junction("j", { x: 350, y: 300 }),
        ],
        [
          pipe("p1", ["j", "3"], ["c", "1"], { bends: [{ x: 350, y: 200 }] }),
          pipe("p2", ["j", "2"], ["d", "2"], {
            bends: [
              { x: 330, y: 180 },
              { x: 250, y: 180 },
              { x: 250, y: 118 },
            ],
          }),
        ],
      );
      const before = pointsOf("p2");
      expect(before[1].x).toBeLessThan(before[0].x - 1);
      const from = port("c", "1");
      const to = { x: 700, y: 500 };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(pointsOf("p2")).toEqual(before);
      await step("pointerup", to, 0);
    });

    it("should take a press within 9 screen pixels of a pipe", async () => {
      await renderSchematic(MOVED, [pipe("e", ["a", "2"], ["b", "1"])]);
      const zone = query(
        `.react-flow__edge[data-id="e"] .react-flow__edge-interaction`,
      );
      expect(getComputedStyle(zone).strokeWidth).toBe("18px");
    });
  });

  describe("tank nozzles", () => {
    const VALVES = [valve("a", { x: 100, y: 100 }), valve("c", { x: 100, y: 420 })];

    /** wallAt returns the point on the screen where the wall of tank t meets the
     * given side, at a share of the side from its top or left end. */
    const wallAt = (side: location.Outer, share: number): xy.XY => {
      const r = query(
        `.react-flow__node[data-id="t"] .${CSS.B("tank")}`,
      ).getBoundingClientRect();
      if (side === "left") return { x: r.left, y: r.top + share * r.height };
      if (side === "right") return { x: r.right, y: r.top + share * r.height };
      if (side === "top") return { x: r.left + share * r.width, y: r.top };
      return { x: r.left + share * r.width, y: r.bottom };
    };

    const nozzlesOf = (s: schematic.Schematic): Record<string, schematic.Nozzle> => {
      const config = s.nodes.find((n) => n.key === "t")?.config;
      if (config?.variant !== "tank") throw new Error("no tank");
      return config.nozzles;
    };

    it("should form a nozzle where a pipe end drops on the wall, and keep the default point that holds a pipe", async () => {
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 })],
        [pipe("e", ["c", "2"], ["t", "7"])],
      );
      await drag(port("a", "2"), wallAt("left", 0.2));
      await waitFor(async () => {
        const stored = await s.stored();
        const nozzles = nozzlesOf(stored);
        const added = Object.keys(nozzles).filter((k) => k !== "7");
        expect(added).toHaveLength(1);
        const [key] = added;
        expect(nozzles["7"]).toEqual({ edge: "left", at: 0.5, blind: false });
        expect(nozzles[key].edge).toBe("left");
        expect(Math.abs(nozzles[key].at - 0.2)).toBeLessThan(0.02);
        expect(ends(stored.edges)).toEqual([`a:2>t:${key}`, "c:2>t:7"]);
      });
    });

    it.each([
      ["drops", false],
      ["is clicked", true],
    ] as const)(
      "should join a handle beside a tank's wall when a line %s on it",
      async (_, clicked) => {
        const s = await renderSchematic([
          ...VALVES,
          tank("t", { x: 400, y: 60 }),
          valve("v", { x: 515, y: 120 }),
        ]);
        const target = port("v", "1");
        // The handle sits within the reach of the tank's wall.
        expect(Math.abs(target.x - wallAt("right", 0.5).x)).toBeLessThan(20);
        const from = port("a", "2");
        if (clicked) {
          const bend = xy.translate(from, { x: 60, y: 0 });
          await drag(from, bend);
          await glide(bend, target, 0);
          await click(target);
        } else await drag(from, target);
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["a:2>v:1"]);
          expect(nozzlesOf(stored)).toEqual({});
        });
      },
    );

    it("should make one pipe when a line drops on a wall beside a free handle", async () => {
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }),
        valve("v", { x: 515, y: 180 }),
      ]);
      // The drop lands on the wall, within React Flow's reach of the valve's handle.
      const at = { x: wallAt("right", 0.5).x, y: port("v", "1").y };
      expect(xy.distance(at, port("v", "1"))).toBeLessThan(30);
      await drag(port("a", "2"), at);
      await waitFor(async () => {
        const { edges } = await s.stored();
        const fromA = edges.filter(
          (e) => e.source.node === "a" || e.target.node === "a",
        );
        expect(fromA).toHaveLength(1);
      });
    });

    it("should make one pipe when a line drops on a handle that lies on a tank's wall", async () => {
      const at = { x: 600, y: 120 };
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }),
        valve("v", at),
      ]);
      // The valve moves until its handle lies on the wall, so a drop on the handle lies
      // as near the wall as the handle.
      const shift = toFlow(wallAt("right", 0.3)).x - toFlow(port("v", "1")).x;
      await act(async () => {
        await client.schematics.dispatch(
          s.key,
          schematic.setNodePosition({
            key: "v",
            position: xy.translate(at, { x: shift, y: 0 }),
          }),
        );
      });
      await waitFor(() =>
        expect(Math.abs(port("v", "1").x - wallAt("right", 0.3).x)).toBeLessThan(0.5),
      );
      await drag(port("a", "2"), port("v", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>v:1"]),
      );
    });

    it("should join a free handle of a tank from past the reach of its wall", async () => {
      const s = await renderSchematic([...VALVES, tank("t", { x: 400, y: 60 })]);
      // The drop lands 25 px out from the tank's right handle: past the reach of the
      // wall, but within React Flow's reach of the handle.
      const at = xy.translate(port("t", "8"), { x: 25, y: 0 });
      await drag(port("a", "2"), at);
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>t:8"]),
      );
    });

    it("should keep a new nozzle clear of the fillets of a wider pipe", async () => {
      const nozzles = { n: { edge: "left", at: 0.5, blind: false } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["c", "2"], ["t", "n"], { strokeWidth: 4 })],
      );
      // The drop lands 22 px from the nozzle: clear of a 10 px pipe, but inside the
      // fillets of the 20 px pipe that holds it.
      const at = wallAt("left", 0.5);
      await drag(port("a", "2"), xy.translate(at, { x: 0, y: -22 }));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(stored.edges.some((e) => e.source.node === "a")).toBe(true);
        expect(Object.keys(nozzlesOf(stored))).toEqual(["n"]);
      });
    });

    it("should snap a nozzle to the middle of a side", async () => {
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }, { n: { edge: "top", at: 0.3, blind: true } }),
      ]);
      await drag(port("a", "2"), xy.translate(wallAt("left", 0.5), { x: 0, y: 5 }));
      await waitFor(async () => {
        const nozzles = nozzlesOf(await s.stored());
        const added = Object.entries(nozzles).filter(([k]) => k !== "n");
        expect(added.map(([, n]) => n)).toEqual([
          { edge: "left", at: 0.5, blind: false },
        ]);
      });
    });

    it("should snap a nozzle to the grid", async () => {
      const s = await renderSchematic(
        [
          ...VALVES,
          tank("t", { x: 400, y: 61 }, { n: { edge: "top", at: 0.3, blind: true } }),
        ],
        [],
        [],
        { snap: { disabled: false, mode: "partner" } },
      );
      await drag(port("a", "2"), wallAt("right", 0.27));
      await waitFor(async () => {
        const nozzles = nozzlesOf(await s.stored());
        const [added] = Object.entries(nozzles).filter(([k]) => k !== "n");
        expect(added?.[1].edge).toBe("right");
        // The nozzle's handle, where its pipe ends, sits on a grid line.
        const { y } = toFlow(port("t", added?.[0] ?? ""));
        expect(Math.abs(y - Math.round(y / 6) * 6)).toBeLessThan(0.1);
      });
    });

    it("should take a nozzle away with its pipe, and bring both back in one undo", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: false } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["a", "2"], ["t", "n"])],
      );
      await drag(port("t", "n"), port("c", "2"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>c:2"]);
        expect(nozzlesOf(stored)).toEqual({});
      });
      s.undo();
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>t:n"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });

    it("should keep a blind nozzle when its pipe leaves", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic(
        [...VALVES, tank("t", { x: 400, y: 60 }, nozzles)],
        [pipe("e", ["a", "2"], ["t", "n"])],
      );
      await drag(port("t", "n"), port("c", "2"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>c:2"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });

    it("should join an agitator to a tank's top nozzle when its mount drops on it, as a pipe end does", async () => {
      const nozzles = { m: { edge: "top", at: 0.5, blind: false } } as const;
      // The mount stands one grid step above the middle of the tank's top.
      const s = await renderSchematic([
        tank("t", { x: 400, y: 160 }, nozzles),
        agitator("g", { x: 461, y: 155 }),
      ]);
      await drag(port("g", "4"), port("t", "m"));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["g:4>t:m"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
      // The neck runs straight down from the mount into the nozzle.
      const { edges } = await s.stored();
      await waitFor(() => {
        const points = pointsOf(edges[0].key);
        expect(points).toHaveLength(2);
        expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
      });
    });

    it("should form a top nozzle where an agitator's mount drops on the wall", async () => {
      const side = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic([
        tank("t", { x: 400, y: 160 }, side),
        agitator("g", { x: 461, y: 155 }, "anchor_agitator"),
      ]);
      await drag(port("g", "4"), xy.translate(wallAt("top", 0.5), { x: 3, y: 0 }));
      await waitFor(async () => {
        const stored = await s.stored();
        const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
        expect(added.map(([, n]) => n)).toEqual([
          { edge: "top", at: 0.5, blind: false },
        ]);
        expect(ends(stored.edges)).toEqual([`g:4>t:${added[0][0]}`]);
      });
    });

    describe("an agitator that lands on a tank", () => {
      const SIDE = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const TOP = { edge: "top", at: 0.5, blind: false } as const;
      /** LISTED is an agitator as the symbol list drops it. */
      const LISTED = {
        variant: "symbol",
        spec: { type: "builtin", name: "agitator" },
        orientation: "left",
      } as const;

      /** move drags agitator g by its body so its mount lands at `to`. The diagram
       * starts a drag once the pointer moves 5 px and measures it from there, so the
       * pointer first leads off by a few pixels. */
      const move = async (to: xy.XY): Promise<void> => {
        const from = body("g");
        const lead = { x: 0, y: 6 };
        const end = xy.translate(from, xy.sub(to, port("g", "4")), lead);
        await step("pointerdown", from, 1);
        await step("pointermove", xy.translate(from, lead), 1);
        await glide(xy.translate(from, lead), end, 1);
        await step("pointerup", end, 0);
      };

      /** dropAt returns where on the screen to drop an agitator from the list so that
       * its mount lands at mount. A drop puts the agitator's corner at the pointer. */
      const dropAt = (mount: xy.XY): xy.XY => {
        const { width, height, at } = BOXES.agitator;
        const unit = toFlow({ x: 1, y: 0 }).x - toFlow(xy.ZERO).x;
        const offset = { x: 1 + laid(width) * at.x, y: 1 + laid(height) * at.y };
        return xy.translate(mount, xy.scale(offset, -1 / unit));
      };

      /** stands checks that the mount of agitator g stands over nozzle on the tank's
       * top, with the neck between them straight. */
      const stands = async (s: Rendered, nozzle: string): Promise<void> => {
        const neck = (await s.stored()).edges[0].key;
        await waitFor(() => {
          const [mount, end] = [toFlow(port("g", "4")), toFlow(port("t", nozzle))];
          expect(Math.abs(mount.x - end.x)).toBeLessThan(0.5);
          expect(end.y - mount.y).toBeGreaterThan(4);
          expect(end.y - mount.y).toBeLessThan(14);
          const points = pointsOf(neck);
          expect(points).toHaveLength(2);
          expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
        });
      };

      it("should form a nozzle under an agitator dragged onto the top, and undo both in one step", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 100 }, "anchor_agitator"),
        ]);
        const before = (await s.stored()).nodes.find((n) => n.key === "g")?.position;
        // The mount lands a few pixels over the top, near its middle.
        await move(xy.translate(wallAt("top", 0.5), { x: 3, y: -5 }));
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n)).toEqual([TOP]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        await stands(s, nozzle);
        s.undo();
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.edges).toEqual([]);
          expect(nozzlesOf(stored)).toEqual(SIDE);
          expect(stored.nodes.find((n) => n.key === "g")?.position).toEqual(before);
        });
      });

      it("should take a free nozzle that an agitator lands near", async () => {
        const nozzles = { m: TOP } as const;
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, nozzles),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("t", "m"), { x: -4, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["g:4>t:m"]);
          expect(nozzlesOf(stored)).toEqual(nozzles);
        });
        await stands(s, "m");
      });

      it("should leave an agitator where it lands near a nozzle that a pipe holds", async () => {
        const nozzles = { m: TOP } as const;
        const s = await renderSchematic(
          [
            tank("t", { x: 400, y: 160 }, nozzles),
            agitator("g", { x: 200, y: 100 }),
            valve("v", { x: 600, y: 40 }),
          ],
          [pipe("vt", ["v", "1"], ["t", "m"])],
        );
        await move(xy.translate(port("t", "m"), { x: -4, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.find((n) => n.key === "g")?.position.x).toBeGreaterThan(
            300,
          );
        });
        await act(async () => {
          await frame();
          await frame();
        });
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["v:1>t:m"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });

      it("should join an agitator dropped from the symbol list onto the top, in one undo step", async () => {
        const s = await renderSchematic([tank("t", { x: 400, y: 160 }, SIDE)]);
        await s.haul(
          [Schematic.createHaulItem({ key: "g", config: LISTED })],
          dropAt(xy.translate(wallAt("top", 0.5), { x: 2, y: -3 })),
        );
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n)).toEqual([TOP]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        await stands(s, nozzle);
        s.undo();
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.map((n) => n.key)).toEqual(["t"]);
          expect(stored.edges).toEqual([]);
          expect(nozzlesOf(stored)).toEqual(SIDE);
        });
      });

      it("should form the nozzle under the mount of an agitator dropped from the list", async () => {
        const s = await renderSchematic([tank("t", { x: 400, y: 160 }, SIDE)]);
        // A drop puts the agitator's corner at the pointer, so its mount lands half
        // its width right of the pointer, near the middle of the top.
        const at = xy.translate(wallAt("top", 0.2), { x: 0, y: -3 });
        const corner = toFlow(at);
        await s.haul([Schematic.createHaulItem({ key: "g", config: LISTED })], at);
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added).toHaveLength(1);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
          // The agitator stands over the nozzle its mount forms, so it moves no more
          // than a grid step sideways from where it landed.
          const x = stored.nodes.find((n) => n.key === "g")?.position.x ?? Infinity;
          expect(Math.abs(x - corner.x)).toBeLessThanOrEqual(Diagram.snap.GRID);
        });
        await stands(s, nozzle);
      });

      it("should join a side entry agitator to the left wall it lands on", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 300 }, "side_entry_agitator"),
        ]);
        // The mount lands a few pixels left of the wall, below its blind nozzle.
        await move(xy.translate(wallAt("left", 0.7), { x: -5, y: 3 }));
        let nozzle = "";
        await waitFor(async () => {
          const stored = await s.stored();
          const added = Object.entries(nozzlesOf(stored)).filter(([k]) => k !== "n");
          expect(added.map(([, n]) => n.edge)).toEqual(["left"]);
          [[nozzle]] = added;
          expect(ends(stored.edges)).toEqual([`g:4>t:${nozzle}`]);
        });
        // The mount stands one grid step left of the nozzle, level with it.
        await waitFor(() => {
          const [mount, end] = [toFlow(port("g", "4")), toFlow(port("t", nozzle))];
          expect(Math.abs(mount.y - end.y)).toBeLessThan(0.5);
          expect(end.x - mount.x).toBeGreaterThan(4);
          expect(end.x - mount.x).toBeLessThan(14);
        });
      });

      it("should take a free default point of a tank that stores no nozzles, and form none", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("t", "2"), { x: -3, y: -10 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(ends(stored.edges)).toEqual(["g:4>t:2"]);
          expect(nozzlesOf(stored)).toEqual({});
        });
        await stands(s, "2");
      });

      it("should leave an agitator where it lands away from a tank's wall", async () => {
        const s = await renderSchematic([
          tank("t", { x: 400, y: 160 }, SIDE),
          agitator("g", { x: 200, y: 100 }),
        ]);
        await move(xy.translate(port("g", "4"), { x: 0, y: 120 }));
        await waitFor(async () => {
          const stored = await s.stored();
          expect(stored.nodes.find((n) => n.key === "g")?.position.y).toBeGreaterThan(
            100,
          );
        });
        await act(async () => {
          await frame();
          await frame();
        });
        const stored = await s.stored();
        expect(stored.edges).toEqual([]);
        expect(nozzlesOf(stored)).toEqual(SIDE);
      });
    });

    it("should join a pipe dropped on a blind nozzle to it", async () => {
      const nozzles = { n: { edge: "left", at: 0.3, blind: true } } as const;
      const s = await renderSchematic([
        ...VALVES,
        tank("t", { x: 400, y: 60 }, nozzles),
      ]);
      await drag(port("a", "2"), xy.translate(port("t", "n"), { x: -2, y: 6 }));
      await waitFor(async () => {
        const stored = await s.stored();
        expect(ends(stored.edges)).toEqual(["a:2>t:n"]);
        expect(nozzlesOf(stored)).toEqual(nozzles);
      });
    });
  });

  describe("containers", () => {
    // A sealed container 300 by 200 with its top left at (300, 60).
    const CONTAINER: NewNode = {
      key: "c",
      position: { x: 300, y: 60 },
      zIndex: -1,
      config: {
        variant: "group_box",
        wall: {
          kind: "sealed",
          outline: { type: "builtin", name: "outline_can" },
          dimensions: { width: 300, height: 200 },
        },
      },
    };
    const parentOf = async (s: Rendered, key: string): Promise<string | undefined> =>
      (await s.stored()).nodes.find((n) => n.key === key)?.parent;

    it.each(["click", "drop"])(
      "should put a new assembly inside a container by %s, undo and redo it",
      async (method) => {
        const listed =
          method === "click" ? "heat_exchanger_jacketed" : "heat_exchanger_coil";
        const s = await renderSchematic([CONTAINER], [], [], { listed });
        if (method === "click") await s.add();
        else
          await s.haul(
            [
              Schematic.createHaulItem({
                key: "bath",
                config: { variant: "symbol", spec: { type: "builtin", name: listed } },
              }),
            ],
            center(query('.react-flow__node[data-id="c"]')),
          );
        const check = async () => {
          const { nodes } = await s.stored();
          expect(nodes).toHaveLength(4);
          const group = nodes.find((n) => n.parent === "c");
          expect(group?.config).toMatchObject({ variant: "group_box", assembly: true });
          const members = nodes.filter((n) => n.parent === group?.key);
          expect(members).toHaveLength(2);
          const tank = members.find(
            (n) => n.config.variant === "tank" && n.config.jacketCoverage == null,
          )!;
          const other = members.find((n) => n !== tank)!;
          if (method === "click") {
            expect(other.config).toMatchObject({ variant: "tank", jacketCoverage: 75 });
            expect(other.position.x).toBeCloseTo(tank.position.x - 16);
            expect(other.zIndex).toBeLessThan(tank.zIndex);
            expect(port(other.key, "7").x).toBeLessThan(port(other.key, "8").x);
            expect(
              document.querySelector(
                `.react-flow__handle[data-nodeid="${other.key}"][data-handleid="1"]`,
              ),
            ).toBeNull();
          } else
            expect(other.config).toMatchObject({
              variant: "symbol",
              spec: { name: "immersion_coil" },
            });
        };
        await waitFor(check);
        if (method === "click")
          await waitFor(() => expect(selectedKeys()).toHaveLength(3));
        s.undo();
        await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(1));
        s.redo();
        await waitFor(check);
      },
    );

    it("should copy a tank assembly with its own mount and move the copied parts together", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "agitator",
      });
      await s.add();
      const original = await nodesOf(s, 3);
      const hit = body("t");
      await tap(hit);
      await waitFor(() => expect(selectedKeys()).toHaveLength(4));
      focusCanvas();
      await pressDuplicate();
      const copied = (await nodesOf(s, 6)).filter(
        (n) => !original.some((o) => o.key === n.key),
      );
      const owner = copied.find((n) => n.config.variant === "group_box")!;
      expect(owner.config).toMatchObject({ assembly: true });
      const host = copied.find((n) => n.config.variant === "tank")!;
      const drive = copied.find((n) => n.config.variant === "symbol")!;
      expect([host.parent, drive.parent]).toEqual([owner.key, owner.key]);
      expect((await s.stored()).edges).toContainEqual(
        expect.objectContaining({
          source: expect.objectContaining({ node: drive.key }),
          target: expect.objectContaining({ node: host.key }),
        }),
      );
      const from = body(host.key);
      await drag(from, xy.translate(from, { x: 30, y: 10 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const by = (before: schematic.Node) =>
          xy.sub(nodes.find((n) => n.key === before.key)!.position, before.position);
        expect(by(host).x).toBeGreaterThan(0);
        expect(by(drive)).toEqual(by(host));
        expect(by(owner)).toEqual(by(host));
        expect(by(original[0])).toEqual(xy.ZERO);
      });
    });

    it("fits a replacement coil immediately and restores the old mount on undo", async () => {
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 300, y: 100 },
            config: { variant: "tank", dimensions: { width: 250, height: 320 } },
          },
        ],
        [],
        [],
        { accessory: "agitator" },
      );
      await s.add();
      const nodes = await nodesOf(s, 3);
      const part = nodes.find((n) => n.config.variant === "symbol")!;
      fireEvent.dblClick(query(`.react-flow__node[data-id="${part.key}"]`));
      await waitFor(() => expect(selectedKeys()).toEqual([part.key]));
      const stored = async () =>
        (await s.stored()).nodes.find((n) => n.key === part.key);
      await s.change("immersion_coil");
      await waitFor(async () =>
        expect(await stored()).toMatchObject({
          position: { x: 300, y: 132 },
          config: { spec: { name: "immersion_coil" }, scale: 2 },
        }),
      );
      s.undo();
      await waitFor(async () => expect(await stored()).toEqual(part));
    });

    it("edits a fitted coil inside its tank without moving its ports", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "coil",
      });
      await s.add();
      const nodes = await nodesOf(s, 3);
      const coil = nodes.find((n) => n.config.variant === "symbol")!;
      const el = query(`.react-flow__node[data-id="${coil.key}"]`);
      fireEvent.dblClick(el);
      await waitFor(() => expect(selectedKeys()).toEqual([coil.key]));
      await step("pointermove", body(coil.key), 0);
      const from = await waitFor(() =>
        center(query(`[data-dimension-node="${coil.key}"][data-dimension="coilSpan"]`)),
      );
      const ports = () => [port(coil.key, "1"), port(coil.key, "2")];
      const before = ports();
      await glide(body(coil.key), from, 0);
      await drag(from, { x: from.x - 10, y: from.y });
      const stored = async () =>
        (await s.stored()).nodes.find((n) => n.key === coil.key)!;
      await waitFor(async () =>
        expect((await stored()).config).toMatchObject({
          ...coil.config,
          coilSpan: expect.any(Number),
        }),
      );
      expect(ports()).toEqual(before);
      expect(el.querySelector(".react-flow__resize-control.handle")).toBeNull();
      s.undo();
      await waitFor(async () => expect((await stored()).config).toEqual(coil.config));
      expect(ports()).toEqual(before);
    });

    it("should move a focused agitator alone and keep its mount through undo", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 200 })], [], [], {
        accessory: "agitator",
      });
      await s.add();
      const nodes = await nodesOf(s, 3);
      const host = nodes.find((n) => n.key === "t")!;
      const drive = nodes.find((n) => n.config.variant === "symbol")!;
      const { edges } = await s.stored();
      expect(edges).toHaveLength(1);
      fireEvent.dblClick(query(`.react-flow__node[data-id="${drive.key}"]`));
      await waitFor(() => expect(selectedKeys()).toEqual([drive.key]));
      const from = body(drive.key);
      await drag(from, xy.translate(from, { x: 0, y: -40 }));
      await waitFor(async () => {
        const next = await s.stored();
        const moved = next.nodes.find((n) => n.key === drive.key)!;
        expect(moved.position.y).toBeLessThan(drive.position.y);
        expect(moved.parent).toBe(drive.parent);
        expect(next.nodes.find((n) => n.key === "t")?.position).toEqual(host.position);
        expect(next.edges).toEqual(edges);
      });
      s.undo();
      await waitFor(async () => {
        const next = await s.stored();
        expect(next.nodes.find((n) => n.key === drive.key)).toEqual(drive);
        expect(next.edges).toEqual(edges);
      });
    });

    it("should select the assembly then the exposed jacket on a later click", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "jacket",
      });
      await s.add();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(3));
      const { nodes } = await s.stored();
      const jacket = nodes.find(
        (n) => n.config.variant === "tank" && n.config.jacketCoverage != null,
      )!;
      const bounds = query(
        `.react-flow__node[data-id="${jacket.key}"]`,
      ).getBoundingClientRect();
      const exposed = {
        x: bounds.left + 0.05 * bounds.width,
        y: bounds.top + 0.15 * bounds.height,
      };
      await waitFor(() =>
        expect(
          document
            .elementFromPoint(exposed.x, exposed.y)
            ?.closest(".react-flow__node")
            ?.getAttribute("data-id"),
        ).toBe(jacket.key),
      );
      await tap(exposed);
      await waitFor(() =>
        expect(selectedKeys()).toEqual(nodes.map((n) => n.key).sort()),
      );
      await tap(exposed);
      await waitFor(() => expect(selectedKeys()).toEqual([jacket.key]));
    });

    it.each(["agitator", "coil", "jacket"] as const)(
      "should add a %s to a grouped tank in one assembly edit",
      async (accessory) => {
        const s = await renderSchematic(
          [CONTAINER, { ...tank("t", { x: 390, y: 70 }), parent: "c" }],
          [],
          [],
          { accessory },
        );
        await s.add();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(nodes).toHaveLength(4);
          const group = nodes.find((n) => n.parent === "c")!;
          expect(group.config).toMatchObject({ assembly: true });
          const part = nodes.find((n) => n.parent === group.key && n.key !== "t")!;
          expect(part).toBeDefined();
          if (accessory === "agitator") {
            expect(edges).toHaveLength(1);
            expect(
              Math.abs(port(part.key, "4").x - port("t", edges[0].target.param).x),
            ).toBeLessThan(1);
          }
          if (accessory === "jacket")
            expect(part.zIndex).toBeLessThan(nodes.find((n) => n.key === "t")!.zIndex);
        });
        s.undo();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(nodes).toHaveLength(2);
          expect(nodes.find((n) => n.key === "t")?.parent).toBe("c");
          expect(edges).toHaveLength(0);
        });
      },
    );

    it("should put a symbol dropped inside a container in it, and undo both in one step", async () => {
      const s = await renderSchematic([CONTAINER, valve("v", { x: 100, y: 100 })]);
      const from = body("v");
      const into = center(query('.react-flow__node[data-id="c"]'));
      await drag(from, into);
      await waitFor(async () => expect(await parentOf(s, "v")).toBe("c"));
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const v = nodes.find((n) => n.key === "v");
        expect(v?.parent).toBeUndefined();
        expect(v?.position).toEqual({ x: 100, y: 100 });
      });
    });

    it("should put a symbol dropped from the Symbols toolbar inside a container in it", async () => {
      const s = await renderSchematic([CONTAINER]);
      await s.haul(
        [
          Schematic.createHaulItem({
            key: "dropped",
            config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
          }),
        ],
        center(query('.react-flow__node[data-id="c"]')),
      );
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(2);
        expect(nodes.find((n) => n.key !== "c")?.parent).toBe("c");
      });
    });

    it("should write the size a container is resized to into its wall", async () => {
      const s = await renderSchematic([CONTAINER], [], ["c"]);
      const from = center(
        query(
          '.react-flow__node[data-id="c"] .react-flow__resize-control.bottom.right',
        ),
      );
      await drag(from, xy.translate(from, { x: 60, y: 40 }));
      await waitFor(async () => {
        const c = (await s.stored()).nodes.find((n) => n.key === "c");
        const wall = schematic.groupBoxNodeConfigZ.parse(c?.config).wall;
        expect(wall?.dimensions.width).toBeGreaterThan(330);
        expect(wall?.dimensions.height).toBeGreaterThan(220);
      });
    });

    it("should take a symbol dragged out of its container out of it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: -300, y: 0 }));
      await waitFor(async () => expect(await parentOf(s, "v")).toBeUndefined());
    });

    it("should keep in its container the copy that an Option-drag out leaves", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: -300, y: 0 }), { altKey: true });
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const copy = nodes.find((n) => !["c", "v"].includes(n.key));
        expect(copy).toMatchObject({ position: { x: 400, y: 140 }, parent: "c" });
        expect(nodes.find((n) => n.key === "v")?.parent).toBeUndefined();
      });
    });

    it("should keep a symbol dragged within its container in it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: 60, y: 30 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "v")?.position.x).toBeGreaterThan(400);
      });
      expect(await parentOf(s, "v")).toBe("c");
      const { nodes } = await s.stored();
      expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 300, y: 60 });
    });

    it("should move the symbols of a container with it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      const wall = query('.react-flow__node[data-id="c"]').getBoundingClientRect();
      const from = { x: wall.left + 20, y: wall.top + 40 };
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const c = nodes.find((n) => n.key === "c");
        const v = nodes.find((n) => n.key === "v");
        expect(c?.position.y).toBeGreaterThan(60);
        expect(v?.position.y).toBe(140 + ((c?.position.y ?? 60) - 60));
      });
      expect(await parentOf(s, "v")).toBe("c");
    });

    describe("wall crossings", () => {
      // The bottom wall of the can runs 0.75 above the bottom of its box, which sits 1
      // inside the node's border.
      const BOTTOM = 60 + 1 + 200 - 0.75;
      const LEAVING = [
        { ...valve("v", { x: 360, y: 140 }), parent: "c" },
        valve("w", { x: 360, y: 400 }),
      ];

      /** marksOf returns where each mark of a wall sits in the diagram: the point where
       * its line crosses the middle of the wall. */
      const marksOf = (): Array<{ mark: string; at: xy.XY }> =>
        Array.from(
          document.querySelectorAll<SVGGElement>(".pluto-lines__mark"),
          (g) => {
            const [, , , , x, y] =
              g
                .getAttribute("transform")
                ?.match(/-?[\d.]+/g)
                ?.map(Number) ?? [];
            return { mark: g.dataset.mark ?? "", at: { x, y } };
          },
        );

      it("should draw a port on the middle of the wall a pipe leaves", async () => {
        await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM, 1);
          expect(marks[0].at.x).toBeGreaterThan(300);
          expect(marks[0].at.x).toBeLessThan(600);
        });
      });

      it("should draw a feedthrough where a wire leaves a sealed wall", async () => {
        await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"], { variant: "electric" })],
        );
        await waitFor(() =>
          expect(marksOf().map((m) => m.mark)).toEqual(["feedthrough"]),
        );
      });

      it("should draw no mark where a pipe leaves a shield", async () => {
        const shield: NewNode = {
          ...CONTAINER,
          config: {
            variant: "group_box",
            wall: {
              kind: "shield",
              outline: { type: "builtin", name: "outline_box" },
              dimensions: { width: 300, height: 200 },
            },
          },
        };
        await renderSchematic(
          [shield, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => expect(pointsOf("e").length).toBeGreaterThan(1));
        expect(marksOf()).toEqual([]);
      });

      it("should draw a port on the drawn edge of a custom outline", async () => {
        // A rounded hull 240 by 160 in the middle of a drawing as big as the box.
        const markup =
          '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 200">' +
          '<ellipse cx="150" cy="100" rx="120" ry="80" fill="none" stroke="#888" ' +
          'stroke-width="2"/></svg>';
        const symbol = await client.schematics.symbols.create({
          name: `hull_${uuid.create()}`,
          data: schematic.symbol.specZ.parse({ drawing: { type: "svg", markup } }),
        });
        const hull: NewNode = {
          ...CONTAINER,
          config: {
            variant: "group_box",
            wall: {
              kind: "sealed",
              outline: { type: "custom", key: symbol.key },
              dimensions: { width: 300, height: 200 },
            },
          },
        };
        await renderSchematic([hull, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        // The box starts 1 inside the node's border, and the hull sits in its middle.
        const [x0, y0] = [301, 61];
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          const { x, y } = marks[0].at;
          const onHull = ((x - x0 - 150) / 120) ** 2 + ((y - y0 - 100) / 80) ** 2;
          expect(onHull).toBeCloseTo(1, 1);
          expect(Math.min(x - x0, x0 + 300 - x, y - y0, y0 + 200 - y)).toBeGreaterThan(
            15,
          );
        });
      });

      /** hullOf creates a custom outline of markup and returns a container of it. */
      const hullOf = async (markup: string): Promise<NewNode> => {
        const symbol = await client.schematics.symbols.create({
          name: `hull_${uuid.create()}`,
          data: schematic.symbol.specZ.parse({ drawing: { type: "svg", markup } }),
        });
        return withOutline({ type: "custom", key: symbol.key });
      };

      const withOutline = (outline: schematic.symbol.Ref): NewNode => ({
        ...CONTAINER,
        config: {
          variant: "group_box",
          wall: { kind: "sealed", outline, dimensions: { width: 300, height: 200 } },
        },
      });

      // A rounded hull 240 by 160 in the middle of a drawing as big as the box.
      const ELLIPSE =
        '<ellipse cx="150" cy="100" rx="120" ry="80" fill="none" stroke="#888" ' +
        'stroke-width="2"/>';
      const svgOf = (shapes: string): string =>
        `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 200">${shapes}</svg>`;

      it("should take no wall from an open shape of a custom outline", async () => {
        const open = await hullOf(
          svgOf('<path d="M30 20 V180 H270 V20" fill="none" stroke="#888"/>'),
        );
        await renderSchematic([open, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        await waitFor(() => {
          expect(pointsOf("e").length).toBeGreaterThan(1);
          expect(query('.react-flow__node[data-id="c"] path[d^="M30"]')).toBeDefined();
        });
        // The trace reports as the outline draws, and the lines lay out a frame later.
        await act(async () => {
          await frame();
          await frame();
        });
        expect(marksOf()).toEqual([]);
      });

      it("should take no wall from a shape of a custom outline that paints nothing", async () => {
        const hull = await hullOf(
          svgOf(`${ELLIPSE}<rect width="300" height="200" fill="none" stroke="none"/>`),
        );
        await renderSchematic([hull, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        const [x0, y0] = [301, 61];
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          const { x, y } = marks[0].at;
          const onHull = ((x - x0 - 150) / 120) ** 2 + ((y - y0 - 100) / 80) ** 2;
          expect(onHull).toBeCloseTo(1, 1);
        });
      });

      it("should drop the trace of a custom outline once it changes or goes", async () => {
        const hull = await hullOf(svgOf(ELLIPSE));
        const s = await renderSchematic(
          [hull, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        // The hull's bottom sits 20 above the can's.
        await waitFor(() => expect(marksOf()[0]?.at.y).toBeLessThan(BOTTOM - 15));
        await client.schematics.dispatch(s.key, [
          schematic.set({
            path: ["nodes", "c", "config", "wall", "outline"],
            value: { type: "builtin", name: "outline_can" },
          }),
        ]);
        await waitFor(() => {
          const marks = marksOf();
          expect(marks).toHaveLength(1);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM, 1);
        });
        await client.schematics.dispatch(s.key, [schematic.removeNode({ key: "c" })]);
        await waitFor(() => expect(marksOf()).toEqual([]));
      });

      it("should move the mark of a wall with its container", async () => {
        const s = await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => expect(marksOf()).toHaveLength(1));
        const wall = query('.react-flow__node[data-id="c"]').getBoundingClientRect();
        const from = { x: wall.left + 20, y: wall.top + 40 };
        await drag(from, xy.translate(from, { x: 0, y: 80 }));
        let moved = 0;
        await waitFor(async () => {
          const { nodes } = await s.stored();
          moved = (nodes.find((n) => n.key === "c")?.position.y ?? 60) - 60;
          expect(moved).toBeGreaterThan(0);
        });
        await waitFor(() => {
          const marks = marksOf();
          expect(marks).toHaveLength(1);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM + moved, 1);
        });
      });
    });
  });

  describe("splice", () => {
    const LINE = [valve("a", { x: 100, y: 100 }), valve("b", { x: 600, y: 100 })];
    const E = pipe("e", ["a", "2"], ["b", "1"]);

    it("should run a pipe through a symbol dragged onto it, and undo both in one step", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 330, y: 300 });
      });
    });

    it("should run a pipe through a symbol box-selected alone and dragged onto it", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      await boxSelect("c");
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
    });

    it("should take back a drag onto a pipe with a pause in one undo step", async () => {
      const s = await renderSchematic([...LINE, valve("c", { x: 330, y: 300 })], [E]);
      const from = body("c");
      await pausedDrag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>b:1"]),
      );
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 330, y: 300 });
      });
    });

    it("should take back a symbol dropped onto a pipe in one undo step", async () => {
      const s = await renderSchematic(LINE, [E]);
      const config = {
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
        orientation: "left",
      } as const;
      await s.haul([Schematic.createHaulItem({ key: "c", config })], midpoint("e"));
      await waitFor(async () => expect((await s.stored()).edges).toHaveLength(2));
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => n.key)).toEqual(["a", "b"]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should turn a symbol to run along the pipe it lands on", async () => {
      const s = await renderSchematic(
        [...LINE, valve("c", { x: 330, y: 300 }, "top")],
        [E],
      );
      const from = body("c");
      await drag(from, { x: from.x, y: midpoint("e").y });
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(edges).toHaveLength(2);
        expect(nodes.find((n) => n.key === "c")?.config).toMatchObject({
          orientation: "left",
        });
      });
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(ends(edges)).toEqual(["a:2>b:1"]);
        const c = nodes.find((n) => n.key === "c");
        expect(c?.config).toMatchObject({ orientation: "top" });
        expect(c?.position).toEqual({ x: 330, y: 300 });
      });
    });
  });

  describe("line menu", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })];

    // The ports of a and b sit at (169.5, 118) and (402.6, 318).
    const BENT = pipe("e", ["a", "2"], ["b", "1"], {
      bends: [
        { x: 300, y: 118 },
        { x: 300, y: 318 },
      ],
    });

    const pick = async (name: RegExp): Promise<void> => {
      const item = await screen.findByRole("menuitem", { name, hidden: true });
      await act(async () => {
        fireEvent.click(item);
        await frame();
      });
    };

    it("should make a corner 45° and square again", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      const corner = await waitFor(() => query(`[${CORNER}="1"]`));
      await rightClick(center(corner));
      await pick(/Make corner 45°/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(3),
      );
      await rightClick(center(await waitFor(() => query(`[${CORNER}="1"]`))));
      await pick(/Make corner square/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(2),
      );
    });

    it("should make every corner of the selected lines 45°", async () => {
      const s = await renderSchematic(
        [...NODES, valve("c", { x: 500, y: 100 }), valve("d", { x: 800, y: 300 })],
        [
          BENT,
          pipe("f", ["c", "2"], ["d", "1"], {
            bends: [
              { x: 700, y: 118 },
              { x: 700, y: 318 },
            ],
          }),
        ],
        ["e", "f"],
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners 45°/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([4, 4]),
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners square/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([2, 2]),
      );
    });

    it("should select the symbols and lines joined to a line", async () => {
      await renderSchematic(
        [...NODES, valve("x", { x: 700, y: 100 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      await rightClick(midpoint("e"));
      await pick(/Select connected/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("a") && selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    it("should select each symbol of the same kind from a symbol's menu", async () => {
      await renderSchematic(
        [
          ...NODES,
          {
            key: "x",
            position: { x: 700, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "ball_valve" },
              orientation: "left",
            },
          },
        ],
        [],
        ["a"],
      );
      await rightClick(center(query('.react-flow__node[data-id="a"]')));
      await pick(/Select same kind/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    const pressMenuKey = async (): Promise<void> => {
      const canvas = query(".pluto-diagram__container");
      if (!(canvas instanceof HTMLElement)) throw new Error("no canvas to focus");
      canvas.focus();
      await act(async () => {
        fireEvent.keyDown(canvas, { key: "Shift", code: "ShiftLeft", shiftKey: true });
        fireEvent.keyDown(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "Shift", code: "ShiftLeft" });
        await frame();
      });
    };

    it("should open the menu over the selection on Shift+F10", async () => {
      // A symbol far below puts a at the top of the view, so the menu fits under it.
      await renderSchematic([...NODES, valve("c", { x: 400, y: 700 })], [], ["a"]);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const symbol = query('.react-flow__node[data-id="a"]').getBoundingClientRect();
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(symbol.left);
      expect(left).toBeLessThan(symbol.right);
      expect(top).toBeGreaterThan(symbol.top);
      expect(top).toBeLessThan(symbol.bottom);
    });

    it("should open the menu over a selected straight line on Shift+F10", async () => {
      await renderSchematic(
        [...NODES, valve("c", { x: 400, y: 100 })],
        [pipe("h", ["a", "2"], ["c", "1"])],
        ["h"],
      );
      const [from, to] = pointsOf("h");
      expect(to.y).toBeCloseTo(from.y);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(from.x);
      expect(left).toBeLessThan(to.x);
      expect(top).toBeCloseTo(from.y, 0);
    });

    it("should route a drawn pipe automatically", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      await rightClick(midpoint("e"));
      await pick(/Route automatically/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toEqual([]),
      );
    });

    it("should draw the name of a line and rename it in place", async () => {
      const s = await renderSchematic(NODES, [
        { ...pipe("e", ["a", "2"], ["b", "1"]), name: "LOX feed" },
      ]);
      const label = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="0"]`),
      );
      fireEvent.doubleClick(label);
      const field = await waitFor(() => query("[contenteditable='true']"));
      if (!(field instanceof HTMLElement)) throw new Error("no label field");
      expect(field.textContent).toBe("LOX feed");
      field.innerText = "LOX main";
      fireEvent.keyDown(field, { key: "Enter" });
      await waitFor(async () => {
        const [edge] = (await s.stored()).edges;
        expect(edge).toMatchObject({
          name: "LOX main",
          config: { label: { text: "" } },
        });
      });
    });

    it("should add a copy of a label where the menu opens, and remove it", async () => {
      const s = await renderSchematic(NODES, [
        pipe("e", ["a", "2"], ["b", "1"], {
          label: { text: "Feed", hidden: false, level: "small", positions: [] },
        }),
      ]);
      await rightClick(midpoint("e"));
      await pick(/Add label here/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(2),
      );
      const copy = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="1"]`),
      );
      await rightClick(center(copy));
      await pick(/Remove label/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(1),
      );
    });
  });

  describe("conversion", () => {
    // A copy of the parts of a schematic that v0.62 stored where lines share a
    // connection point: two valves, and two junctions with all four ports in use.
    const part = (
      key: string,
      x: number,
      y: number,
      name: string,
      orientation: location.Outer,
    ): NewNode => ({
      key,
      position: { x, y },
      config: { variant: "symbol", spec: { type: "builtin", name }, orientation },
    });
    const NODES = [
      part("n36", 900, 560, "solenoid_valve", "top"),
      part("n67", 1205, 370, "solenoid_valve", "top"),
      part("n68", 1065, 790, "cross_junction", "left"),
      part("n69", 1125, 775, "solenoid_valve", "left"),
      part("n70", 1280, 765, "vacuum_pump", "left"),
      part("n71", 1210, 715, "relief_valve", "left"),
      part("n89", 1665, 230, "compressor", "left"),
      part("n90", 1565, 290, "solenoid_valve", "left"),
      part("n91", 1830, 235, "relief_valve", "top"),
      part("n92", 1475, 370, "cross_junction", "left"),
      part("n94", 1475, 425, "cross_junction", "left"),
      part("n95", 1460, 470, "solenoid_valve", "top"),
      part("n96", 1585, 455, "solenoid_valve", "top"),
      part("n102", 1460, 810, "solenoid_valve", "top"),
      part("n126", 1775, 830, "manual_valve", "top"),
      part("n128", 1475, 935, "cross_junction", "left"),
      part("n130", 1350, 860, "solenoid_valve", "left"),
      part("n131", 1325, 925, "solenoid_valve", "left"),
      part("n132", 1590, 850, "relief_valve", "top"),
    ].map((n) => ({
      ...n,
      position: { x: n.position.x - 850, y: n.position.y - 200 },
    }));
    const line = (
      key: string,
      source: string,
      target: string,
      strokeWidth: number,
    ): NewEdge => {
      const [sn, sp] = source.split(":");
      const [tn, tp] = target.split(":");
      return pipe(key, [sn, sp], [tn, tp], { strokeWidth });
    };
    const EDGES = [
      line("e81", "n68:2", "n69:1", 2),
      line("e82", "n69:2", "n70:1", 2),
      line("e83", "n69:1", "n71:1", 1),
      line("e107", "n89:4", "n90:2", 2),
      line("e109", "n91:1", "n90:2", 1),
      line("e112", "n90:1", "n92:2", 2),
      line("e114", "n92:3", "n94:4", 3),
      line("e115", "n67:1", "n94:1", 2),
      line("e116", "n94:3", "n95:2", 2),
      line("e117", "n94:2", "n96:2", 2),
      line("e124", "n36:2", "n94:1", 2),
      line("e133", "n102:1", "n128:4", 3),
      line("e134", "n128:2", "n126:1", 3),
      line("e136", "n128:1", "n131:2", 2),
      line("e144", "n130:2", "n128:3", 2),
      line("e145", "n132:2", "n128:2", 1),
    ];

    /** sharedOf returns each handle that more than one line holds. */
    const sharedOf = ({ edges }: schematic.Schematic): string[] => {
      const handles = edges
        .flatMap((e) => [e.source, e.target])
        .map(({ node, param }) => `${node}:${param}`);
      return [...new Set(handles.filter((h, i) => handles.indexOf(h) !== i))].sort();
    };

    const SHARED = ["n128:2", "n69:1", "n90:2", "n94:1"];

    /** convert renders the schematic for a viewer, then turns on edit mode and waits
     * for the tees. */
    const convert = async (): Promise<Rendered> => {
      const s = await renderSchematic(NODES, EDGES, [], { editable: false });
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(SHARED);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      return s;
    };

    it("should put tees at the shared points of a v0.62 schematic only once a person edits it", async () => {
      const s = await convert();
      const { nodes, edges } = await s.stored();
      const added = nodes.filter((n) => !NODES.some((m) => m.key === n.key));
      expect(added).toHaveLength(4);
      for (const j of added)
        expect(
          edges.filter((e) => e.source.node === j.key || e.target.node === j.key),
        ).toHaveLength(3);
    });

    // The second client stands in for another Console that opened the schematic before
    // it converted, and sends the same conversion.
    it("should hold one set of tees when a second client sends the same conversion", async () => {
      const sent = vi.spyOn(client.schematics, "dispatch");
      onTestFinished(() => sent.mockRestore());
      const s = await renderSchematic(NODES, EDGES, [], { editable: false });
      const remote = createTestClient();
      await remote.schematics.retrieve({ key: s.key });
      const remoteSent = spyOnSend(remote);
      // A new client reads what the Core holds, not a cache.
      const read = async () => {
        const { nodes, edges } = await createTestClient().schematics.retrieve({
          key: s.key,
        });
        return { nodes, edges };
      };
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      const converted = await read();
      const conversion = sent.mock.calls.find(
        ([, , opts]) => opts?.unrecorded === true,
      );
      assert(conversion != null);
      await remote.schematics.dispatch(...conversion);
      expect(requestsTo(remoteSent, "/schematic/dispatch")).toHaveLength(1);
      expect(await read()).toEqual(converted);
      const added = converted.nodes.filter((n) => !NODES.some((m) => m.key === n.key));
      expect(added).toHaveLength(SHARED.length);
    });

    it("should give no line the color of the symbol it leaves", async () => {
      // A new pipe out of a colored tank takes its color. A converted line keeps none.
      const red = { type: "fixed", value: "#ff0000" } as const;
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: xy.ZERO,
            config: { variant: "tank", strokeColor: red },
          },
          valve("v1", { x: 400, y: 0 }),
          valve("v2", { x: 400, y: 200 }),
        ],
        [pipe("q1", ["t", "8"], ["v1", "1"]), pipe("q2", ["t", "8"], ["v2", "1"])],
        [],
        { editable: false },
      );
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      const { edges } = await s.stored();
      expect(edges).toHaveLength(3);
      expect(edges.filter((e) => e.config.strokeColor != null)).toEqual([]);
    });

    it("should put tees at the shared points once a symbol with no lines measures last", async () => {
      // React Flow measures a symbol only once its box has a size. An important rule in
      // the first layer beats the important border Pluto gives every symbol.
      const hidden = document.createElement("style");
      hidden.textContent = `@layer lyra.base {
        .react-flow__node[data-id="late"] {
          width: 0 !important;
          height: 0 !important;
          border: 0 !important;
        }
      }`;
      document.head.appendChild(hidden);
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("c", { x: 400, y: 200 }),
          valve("late", { x: 700, y: 400 }),
        ],
        [pipe("p1", ["a", "2"], ["b", "1"]), pipe("p2", ["a", "2"], ["c", "1"])],
      );
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(["a:2"]);
      hidden.remove();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should put tees at the shared points when the router finds no path for a line", async () => {
      // Four tanks wall valve d in, so no path reaches it.
      const wall = (
        key: string,
        x: number,
        y: number,
        width: number,
        height: number,
      ) => ({
        key,
        position: { x, y },
        config: { variant: "tank" as const, dimensions: { width, height } },
      });
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("c", { x: 400, y: 200 }),
          wall("top", 400, 380, 300, 40),
          wall("bottom", 400, 580, 300, 40),
          wall("left", 400, 380, 40, 240),
          wall("right", 660, 380, 40, 240),
          valve("d", { x: 500, y: 480 }),
          valve("e", { x: 900, y: 480 }),
        ],
        [pipe("p1", ["a", "2"], ["b", "1"]), pipe("p2", ["a", "2"], ["c", "1"])],
        [],
        { editable: false },
      );
      // The render waits for every line to draw, so the line that cannot comes after.
      await client.schematics.dispatch(s.key, [
        schematic.addEdge({ edge: pipe("q", ["d", "2"], ["e", "1"]) }),
      ]);
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(document.querySelector(`.react-flow__edge[data-id="q"] path`)).toBeNull();
      expect(sharedOf(await s.stored())).toEqual(["a:2"]);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should skip the lines of a custom symbol that has not loaded, and convert them at the next edit", async () => {
      const data = Schematic.Node.BUILTINS.get("valve");
      if (data == null) throw new Error("no built-in valve");
      const symbol = await client.schematics.symbols.create({
        name: `valve_${uuid.create()}`,
        data,
      });
      // The viewer connects after the symbol exists, so it must fetch it. The fetch
      // waits until the spec lets it go.
      let release = (): void => {};
      const released = new Promise<void>((resolve) => (release = resolve));
      const held: Middleware = async (ctx, next) => {
        if (ctx.target.endsWith("/schematic/symbol/retrieve")) await released;
        return await next(ctx);
      };
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("d", { x: 100, y: 400 }),
          valve("e", { x: 400, y: 300 }),
          valve("f", { x: 400, y: 500 }),
        ],
        [
          pipe("p1", ["a", "2"], ["b", "1"]),
          pipe("q1", ["d", "2"], ["e", "1"]),
          pipe("q2", ["d", "2"], ["f", "1"]),
        ],
        [],
        { editable: false, viewer: createTestClient({ middleware: [held] }) },
      );
      // The render waits for each symbol to draw, so the custom one comes after.
      await client.schematics.dispatch(s.key, [
        schematic.setNode({
          node: {
            key: "c",
            position: { x: 400, y: 200 },
            config: {
              variant: "symbol",
              spec: { type: "custom", key: symbol.key },
              orientation: "left",
            },
          },
        }),
        schematic.addEdge({ edge: pipe("p2", ["a", "2"], ["c", "1"]) }),
      ]);
      await waitFor(() => query('.react-flow__node[data-id="c"]'));
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(["a:2", "d:2"]);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual(["a:2"]));
      release();
      await waitFor(() => expect(pointsOf("p2").length).toBeGreaterThan(1));
      s.edit();
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should leave the tees when a person undoes", async () => {
      const s = await convert();
      const converted = await s.stored();
      s.undo();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(await s.stored()).toEqual(converted);
    });

    it("should change nothing when a person edits the schematic again", async () => {
      const s = await convert();
      const converted = await s.stored();
      s.edit();
      s.edit();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(await s.stored()).toEqual(converted);
    });
  });

  describe("snap", () => {
    const HANDLES: Diagram.snap.State = { disabled: false, mode: "handles" };
    const PARTNER: Diagram.snap.State = { disabled: false, mode: "partner" };
    const BOX: Diagram.snap.State = { disabled: false, mode: "box" };

    const onGrid = (v: number): boolean => {
      const cells = v / Diagram.snap.GRID;
      return Math.abs(cells - Math.round(cells)) < 1e-3;
    };

    const positionOf = async (s: Rendered, key: string): Promise<xy.XY> => {
      const n = (await s.stored()).nodes.find((n) => n.key === key);
      if (n == null) throw new Error(`no node ${key}`);
      return n.position;
    };

    const CONTROL: Keys = { ctrlKey: true };

    // A held key sets its own flag on its press, and on each event until its release.
    const hold = (key: "Control" | "Shift", keys: Keys): void =>
      void fireEvent.keyDown(window, { key, code: `${key}Left`, ...keys });

    const release = (key: "Control" | "Shift"): void =>
      void fireEvent.keyUp(window, { key, code: `${key}Left` });

    it("should put a side port on the grid and the box corner on the other axis", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], [], {
        snap: HANDLES,
      });
      const from = body("a");
      await drag(from, xy.translate(from, { x: 17, y: 23 }));
      await waitFor(async () => {
        const { x } = await positionOf(s, "a");
        expect(x).not.toBe(100);
        expect(onGrid(x)).toBe(true);
      });
      expect(onGrid(toFlow(port("a", "1")).y)).toBe(true);
    });

    it("should move freely while Command is held", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], [], {
        snap: HANDLES,
      });
      const from = body("a");
      const before = toFlow(from);
      hold("Control", CONTROL);
      await drag(from, xy.translate(from, { x: 17, y: 23 }), CONTROL);
      release("Control");
      const moved = xy.sub(toFlow(body("a")), before);
      expect(onGrid(100 + moved.x)).toBe(false);
      await waitFor(async () => {
        const { x, y } = await positionOf(s, "a");
        expect(x).toBeCloseTo(100 + moved.x);
        expect(y).toBeCloseTo(100 + moved.y);
      });
    });

    it("should line a port up with the port at the other end of its pipe", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        [],
        { snap: PARTNER },
      );
      const target = toFlow(port("a", "2")).y;
      const from = body("b");
      // 4 px off the line through the partner port, in diagram pixels.
      const zoom = new DOMMatrix(
        getComputedStyle(query(".react-flow__viewport")).transform,
      ).a;
      const to = {
        x: from.x,
        y: from.y + port("a", "2").y - port("b", "1").y + 4 * zoom,
      };
      await step("pointerdown", from, 1);
      // The diagram starts a drag once the pointer moves 5 px, and measures the drag
      // from there.
      const lead = { x: 0, y: 6 };
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), xy.translate(to, lead), 1);
      // The guide runs through the partner port, out to the moved one.
      const guide = query(".pluto-diagram__snap-guide--x").getBoundingClientRect();
      expect(Math.abs(guide.top - port("a", "2").y)).toBeLessThan(1);
      expect(guide.height).toBeLessThan(2);
      // A guide ends at the outer edge of each port.
      expect(Math.abs(guide.left - port("a", "2").x)).toBeLessThan(4);
      expect(Math.abs(guide.right - port("b", "1").x)).toBeLessThan(4);
      await step("pointerup", xy.translate(to, lead), 0);
      expect(document.querySelector(".pluto-diagram__snap-guide--x")).toBeNull();
      expect(toFlow(port("b", "1")).y).toBeCloseTo(target);
      await waitFor(async () => expect((await positionOf(s, "b")).y).not.toBe(300));
    });

    it("should snap through three tees to the far port and keep each pipe straight", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 250, y: 40 }, "bottom"),
          junction("first", { x: 223, y: 160 }),
          junction("middle", { x: 223, y: 240 }),
          junction("last", { x: 219, y: 320 }),
          valve("b", { x: 200, y: 400 }, "bottom"),
          valve("side", { x: 50, y: 220 }),
        ],
        [
          pipe("in", ["a", "2"], ["first", "4"]),
          pipe("one", ["first", "3"], ["middle", "4"]),
          pipe("two", ["last", "4"], ["middle", "3"]),
          pipe("out", ["last", "3"], ["b", "1"]),
          pipe("branch", ["middle", "1"], ["side", "2"]),
        ],
        [],
        { snap: PARTNER },
      );
      const target = toFlow(port("b", "1")).x;
      const from = body("a");
      const lead = { x: -6, y: 0 };
      const to = xy.translate(from, {
        x: port("first", "4").x - port("a", "2").x + lead.x,
        y: 0,
      });
      await step("pointerdown", from, 1);
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), to, 1);
      const guide = query(".pluto-diagram__snap-guide--y").getBoundingClientRect();
      expect(Math.abs(guide.left - port("b", "1").x)).toBeLessThan(1);
      expect(Math.abs(guide.bottom - port("b", "1").y)).toBeLessThan(4);
      await step("pointerup", to, 0);
      await waitFor(async () => expect((await positionOf(s, "a")).x).not.toBe(250));
      expect(toFlow(port("a", "2")).x).toBeCloseTo(target, 1);
      expect(await positionOf(s, "b")).toEqual({ x: 200, y: 400 });
      expect(await positionOf(s, "middle")).toEqual({ x: 207, y: 224 });
      for (const key of ["in", "one", "two", "out"]) {
        const points = pointsOf(key);
        expect(points, key).toHaveLength(2);
        for (const p of points) expect(toFlow(p).x, key).toBeCloseTo(target, 1);
      }
    });

    it("should leave a box resized from the top left where the pointer puts it", async () => {
      const s = await renderSchematic(
        [{ key: "b", position: { x: 100, y: 100 }, config: { variant: "box" } }],
        [],
        ["b"],
        { snap: BOX },
      );
      const corner = center(
        query('.react-flow__node[data-id="b"] .react-flow__resize-control.top.left'),
      );
      // A mouse event takes whole pixels, so the pointer travels exactly 13 px, and the
      // view is at zoom 1. The corner keeps the aspect, so the top moves too.
      const from = { x: Math.round(corner.x), y: Math.round(corner.y) };
      await drag(from, xy.translate(from, { x: -13, y: 0 }));
      await waitFor(async () => {
        const { x, y } = await positionOf(s, "b");
        expect(x).toBe(87);
        expect(onGrid(x)).toBe(false);
        expect(y).toBeLessThan(100);
        expect(onGrid(y)).toBe(false);
      });
    });

    it("should leave a line end where the pointer puts it", async () => {
      const s = await renderSchematic(
        [{ key: "l", position: { x: 100, y: 100 }, config: { variant: "line" } }],
        [],
        ["l"],
        { snap: BOX },
      );
      const start = center(
        query('.react-flow__node[data-id="l"] .pluto-line__end[data-index="0"]'),
      );
      // The moved start is the new top left of the line, so the node moves with it.
      const from = { x: Math.round(start.x), y: Math.round(start.y) };
      await resizeTo(from, xy.translate(from, { x: -13, y: -7 }), "Length · 113 px");
      await waitFor(async () =>
        expect(await positionOf(s, "l")).toEqual({ x: 87, y: 93 }),
      );
    });

    describe("arrow keys", () => {
      const nudge = async (
        snap: Diagram.snap.State,
        key: string,
        shift = false,
      ): Promise<number> => {
        const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], ["a"], {
          snap,
        });
        (query('.react-flow__node[data-id="a"]') as HTMLElement).focus();
        const keys: Keys = { shiftKey: shift };
        if (shift) hold("Shift", keys);
        await press(key, keys);
        if (shift) release("Shift");
        let x = 100;
        await waitFor(async () => {
          x = (await positionOf(s, "a")).x;
          expect(x).not.toBe(100);
        });
        return x;
      };

      it("should move to the next grid line with snapping on", async () => {
        expect(await nudge(HANDLES, "ArrowRight")).toBe(102);
      });

      it("should move 1 px on Shift with snapping on", async () => {
        expect(await nudge(HANDLES, "ArrowLeft", true)).toBe(99);
      });

      it("should move 1 px with snapping off", async () => {
        expect(await nudge({ ...HANDLES, disabled: true }, "ArrowRight")).toBe(101);
      });

      it("should move one grid step on Shift with snapping off", async () => {
        expect(await nudge({ ...HANDLES, disabled: true }, "ArrowRight", true)).toBe(
          106,
        );
      });
    });
  });

  // The screen is the diagram at zoom 1, so a box on the screen has the size it has in
  // the diagram.
  const boxOf = (key: string): box.Box => {
    const r = query(`.react-flow__node[data-id="${key}"]`).getBoundingClientRect();
    return box.construct(
      toFlow({ x: r.left, y: r.top }),
      toFlow({ x: r.right, y: r.bottom }),
    );
  };

  const nodesOf = async (s: Rendered, count: number): Promise<schematic.Node[]> => {
    let nodes: schematic.Node[] = [];
    await waitFor(async () => {
      nodes = (await s.stored()).nodes;
      expect(nodes).toHaveLength(count);
    });
    return nodes;
  };

  const focusCanvas = (): void =>
    (query(".pluto-diagram__container") as HTMLElement).focus();

  const pressDuplicate = async (): Promise<void> =>
    await act(async () => {
      const target = document.activeElement ?? document.body;
      fireEvent.keyDown(target, { key: "Control", code: "ControlLeft", ctrlKey: true });
      fireEvent.keyDown(target, { key: "d", code: "KeyD", ctrlKey: true });
      fireEvent.keyUp(target, { key: "d", code: "KeyD", ctrlKey: true });
      fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
      await frame();
    });

  // Copies the selection and pastes it at the pointer, through the clipboard events. A
  // fireEvent call copies its clipboardData, so the events are built here to share one.
  const copyAndPaste = async (): Promise<void> =>
    await act(async () => {
      const clipboardData = new DataTransfer();
      const target = query(".pluto-diagram__container");
      for (const type of ["copy", "paste"])
        target.dispatchEvent(
          new ClipboardEvent(type, { bubbles: true, cancelable: true, clipboardData }),
        );
      await frame();
    });

  // The copy lands right of the selection by its width and 24 px, on the grid.
  const besideOf = (width: number): number =>
    Math.ceil((width + 24) / Diagram.snap.GRID) * Diagram.snap.GRID;

  describe("place", () => {
    const BOX: Diagram.snap.State = { disabled: false, mode: "box" };
    // The view fits these when it mounts, so a landing does not move the view.
    const FAR = [valve("y", { x: 0, y: 0 }), valve("z", { x: 600, y: 402 })];

    const onGrid = ({ x, y }: xy.XY): boolean =>
      [x, y].every((v) => {
        const cells = v / Diagram.snap.GRID;
        return Math.abs(cells - Math.round(cells)) < 1e-3;
      });

    const landed = (s: Rendered): string[] =>
      s.onSelectionChange.mock.calls.flatMap(([keys, options]) =>
        options?.placed === true ? keys : [],
      );

    const add = async (s: Rendered): Promise<schematic.Node> => {
      const count = landed(s).length;
      await s.add();
      await waitFor(() => expect(landed(s)).toHaveLength(count + 1));
      const key = landed(s)[count];
      const node = (await s.stored()).nodes.find((n) => n.key === key);
      if (node == null) throw new Error(`symbol ${key} did not land`);
      return node;
    };

    it("should land a symbol added with no position at the view center, on the grid, and select it", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const node = await add(s);
      expect(onGrid(node.position)).toBe(true);
      const middle = toFlow(center(query(".react-flow")));
      expect(xy.distance(box.center(boxOf(node.key)), middle)).toBeLessThan(
        Diagram.snap.GRID,
      );
      expect(s.onSelectionChange).toHaveBeenLastCalledWith([node.key], {
        placed: true,
      });
    });

    it("should choose the container at each assembly's final center", async () => {
      const container: NewNode = {
        key: "c",
        position: { x: 210, y: 92 },
        config: {
          variant: "group_box",
          wall: {
            kind: "sealed",
            outline: { type: "builtin", name: "outline_can" },
            dimensions: { width: 220, height: 260 },
          },
        },
      };
      const s = await renderSchematic([...FAR, container], [], [], {
        snap: BOX,
        listed: "heat_exchanger_coil",
      });
      const addAssembly = async () => {
        const count = landed(s).length;
        await s.add();
        await waitFor(() => expect(landed(s)).toHaveLength(count + 3));
        const keys = landed(s).slice(count);
        const { nodes } = await s.stored();
        return nodes.find(
          (n) => keys.includes(n.key) && n.config.variant === "group_box",
        )!;
      };
      const first = await addAssembly();
      expect(first.parent).toBe("c");
      const second = await addAssembly();
      expect(box.center(boxOf(second.key)).x).toBeGreaterThan(430);
      expect(second.parent).toBeUndefined();
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(6));
      s.redo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(9);
        expect(nodes.find((n) => n.key === second.key)?.parent).toBeUndefined();
      });
    });

    it("should land the next symbol right of the last by its width and 24 px", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const first = await add(s);
      const second = await add(s);
      const gap = box.left(boxOf(second.key)) - box.right(boxOf(first.key));
      expect(Math.abs(gap - 24)).toBeLessThanOrEqual(Diagram.snap.GRID / 2);
      expect(box.center(boxOf(second.key)).y).toBeCloseTo(
        box.center(boxOf(first.key)).y,
        0,
      );
    });

    it("should land at the view center again once the last symbol moves", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const first = await add(s);
      const from = body(first.key);
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const moved = (await s.stored()).nodes.find((n) => n.key === first.key);
        expect(moved?.position).not.toEqual(first.position);
      });
      const second = await add(s);
      expect(second.position).toEqual(first.position);
    });

    it("should start a row under the first when the next spot leaves the view", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      const r = query(".react-flow").getBoundingClientRect();
      const view = box.construct(
        toFlow({ x: r.left, y: r.top }),
        toFlow({ x: r.right, y: r.bottom }),
      );
      const first = await add(s);
      const row = [first.key];
      let node = await add(s);
      for (let i = 0; node.position.x > first.position.x; i++) {
        expect(i).toBeLessThan(20);
        expect(box.contains(view, boxOf(node.key))).toBe(true);
        row.push(node.key);
        node = await add(s);
      }
      expect(row.length).toBeGreaterThan(1);
      expect(node.position.x).toEqual(first.position.x);
      const bottom = Math.max(...row.map((k) => box.bottom(boxOf(k))));
      const gap = box.top(boxOf(node.key)) - bottom;
      expect(Math.abs(gap - 24)).toBeLessThanOrEqual(Diagram.snap.GRID / 2);
      expect(box.contains(view, boxOf(node.key))).toBe(true);
    });

    it("should take back a landed symbol in one undo step", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      await add(s);
      s.undo();
      await nodesOf(s, FAR.length);
    });

    it("should give the canvas the focus, so Control+D copies the landed symbol", async () => {
      const s = await renderSchematic(FAR, [], [], { snap: BOX });
      screen.getByText("Add part").focus();
      const node = await add(s);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
      await pressDuplicate();
      await nodesOf(s, FAR.length + 2);
    });
  });

  describe("duplicate", () => {
    it("should copy the selection to its right on Control+D and select the copy", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      const { width } = box.dims(boxOf("a"));
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 2);
      const copy = nodes.find((n) => n.key !== "a")!;
      expect(copy.position).toEqual({ x: 102 + besideOf(width), y: 102 });
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
    });

    it("should select one symbol after an undo takes the copy away", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      focusCanvas();
      await pressDuplicate();
      const copy = (await nodesOf(s, 2)).find((n) => n.key !== "a")!;
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
      s.undo();
      await nodesOf(s, 1);
      await tap(body("a"));
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual(["a"]),
      );
      expect(document.querySelector(`.${CSS.BM("schematic", "multi")}`)).toBeNull();
    });

    it("should repeat the person's move of the copy on a second Control+D", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      focusCanvas();
      await pressDuplicate();
      const copy = (await nodesOf(s, 2)).find((n) => n.key !== "a")!;
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([copy.key]),
      );
      const from = body(copy.key);
      await drag(from, xy.translate(from, { x: -30, y: 90 }));
      let moved = copy.position;
      await waitFor(async () => {
        moved = (await s.stored()).nodes.find((n) => n.key === copy.key)!.position;
        expect(moved).not.toEqual(copy.position);
      });
      focusCanvas();
      await pressDuplicate();
      const third = (await nodesOf(s, 3)).find(
        (n) => ![copy.key, "a"].includes(n.key),
      )!;
      expect(third.position).toEqual(
        xy.translate(moved, xy.sub(moved, { x: 102, y: 102 })),
      );
    });

    it("should copy each pipe between two copied symbols", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 102, y: 102 }), valve("b", { x: 402, y: 102 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        ["a", "b"],
      );
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 4);
      const copies = nodes.filter((n) => !["a", "b"].includes(n.key));
      await waitFor(async () => {
        const { edges } = await s.stored();
        expect(edges).toHaveLength(2);
        const copied = edges.find((e) => e.key !== "e")!;
        expect(copies.map((n) => n.key)).toContain(copied.source.node);
        expect(copies.map((n) => n.key)).toContain(copied.target.node);
      });
    });

    it("should duplicate from the menu of a symbol", async () => {
      const s = await renderSchematic([valve("a", { x: 102, y: 102 })], [], ["a"]);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Duplicate/, hidden: true }),
      );
      await nodesOf(s, 2);
    });
  });

  describe("Option-drag", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })];
    const PIPE = pipe("e", ["a", "2"], ["b", "1"]);
    const ALT = { altKey: true };

    it("should leave a copy wired to the pipes out of the drag", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes).toHaveLength(3);
        const copy = nodes.find((n) => !["a", "b"].includes(n.key))!;
        expect(copy.position).toEqual({ x: 400, y: 100 });
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
        expect(ends(edges)).toEqual([`a:2>${copy.key}:1`]);
      });
    });

    it("should take back the copy and the move in one undo step", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 400, y: 100 }],
        ]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should take back the copy and a move with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 400, y: 100 }],
        ]);
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });

    it("should keep a drag just before an Option-drag out of its undo step", async () => {
      // With no pipes, both drags move the same symbol and nothing else.
      const s = await renderSchematic(NODES, [], ["b"]);
      const from = body("b");
      const by = { x: 0, y: 60 };
      await drag(from, xy.translate(from, by));
      // React Flow starts moving the valve after its drag threshold, so the pointer
      // can stop on a resize grip. Grab the valve again at its new center.
      const moved = body("b");
      const placed = toFlow(moved);
      await drag(moved, xy.translate(moved, by), ALT);
      await nodesOf(s, 3);
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(2);
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
        expect(near(toFlow(body("b")), placed)).toBe(true);
      });
    });

    it("should repeat the move on the next Control+D", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }), ALT);
      let moved = NODES[1].position;
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(3);
        moved = nodes.find((n) => n.key === "b")!.position;
        expect(moved.y).toBeGreaterThan(100);
      });
      focusCanvas();
      await pressDuplicate();
      const nodes = await nodesOf(s, 4);
      const known = new Set(["a", "b", ...nodes.slice(0, 3).map((n) => n.key)]);
      const last = nodes.find((n) => !known.has(n.key)) ?? nodes[3];
      expect(last.position).toEqual(
        xy.translate(moved, xy.sub(moved, NODES[1].position)),
      );
    });

    it("should move a symbol without a copy when Option is not held", async () => {
      const s = await renderSchematic(NODES, [PIPE], ["b"]);
      const from = body("b");
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(100);
      });
      expect((await s.stored()).nodes).toHaveLength(2);
    });
  });

  describe("dimension grips", () => {
    const mixer = (key: string, x: number, scale: number): NewNode => ({
      key,
      position: { x, y: 200 },
      config: {
        variant: "symbol",
        spec: { type: "builtin", name: "agitator" },
        scale,
        orientation: "top",
        mirrored: true,
        impellerDiameter: 40,
        shaftLength: 50,
      },
    });
    const grip = (field: string): Element =>
      query(`[data-dimension-node="a"][data-dimension="${field}"]`);

    it("keeps both pipes on the pressure ports through a spacing change and undo", async () => {
      const sensor: NewNode = {
        key: "a",
        position: { x: 300, y: 180 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "differential_pressure_transmitter" },
          orientation: "left",
          portSpacing: 72,
        },
      };
      const s = await renderSchematic(
        [sensor, valve("b", { x: 90, y: 220 }), valve("c", { x: 530, y: 220 })],
        [pipe("l", ["b", "2"], ["a", "1"]), pipe("r", ["a", "2"], ["c", "1"])],
        ["a"],
      );
      const connected = (spacing: number) => {
        const left = port("a", "1");
        const right = port("a", "2");
        expect(right.x - left.x).toBeCloseTo(spacing, 0);
        expect(near(pointsOf("l").at(-1)!, left)).toBe(true);
        expect(near(pointsOf("r")[0], right)).toBe(true);
      };
      await waitFor(() => connected(72));
      await step("pointermove", body("a"), 0);
      const from = center(grip("portSpacing"));
      await glide(body("a"), from, 0);
      const to = { x: from.x + 10, y: from.y };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      connected(92);
      await step("pointerup", to, 0);
      await waitFor(() => connected(92));
      s.undo();
      await waitFor(() => connected(72));
    });

    it("changes only compatible unlocked impellers by the same distance and undoes a paused drag once", async () => {
      const s = await renderSchematic(
        [
          mixer("a", 100, 2),
          mixer("b", 400, 1),
          { ...mixer("c", 600, 1), locked: true },
          valve("v", { x: 800, y: 200 }),
        ],
        [],
        ["a", "b", "c", "v"],
      );
      await step("pointermove", body("a"), 0);
      const from = center(grip("impellerDiameter"));
      const shaft = center(grip("shaftLength"));
      expect(from.x).toBeCloseTo(shaft.x);
      expect(from.y - shaft.y).toBeCloseTo(40);
      fireEvent.pointerOver(grip("impellerDiameter"));
      expect(query('[data-dimension-node="b"]').getAttribute("data-dimension")).toBe(
        "impellerDiameter",
      );
      expect(document.querySelector('[data-dimension-node="c"]')).toBeNull();
      const diameters = async () =>
        (await s.stored()).nodes.map(({ config }) =>
          config.variant === "symbol" ? config.impellerDiameter : undefined,
        );
      await pausedDrag(from, { x: from.x, y: from.y + 20 });
      await waitFor(async () =>
        expect(await diameters()).toEqual([60, 80, 40, undefined]),
      );
      s.undo();
      await waitFor(async () =>
        expect(await diameters()).toEqual([40, 40, 40, undefined]),
      );
    });

    it.each([
      ["paddle_agitator", "impellerHeight", 26, 0, 10, 46],
      ["differential_pressure_transmitter", "portSpacing", 72, 10, 0, 92],
      ["pressure_transmitter", "mountingHeight", 40, 0, -12, 52],
      ["vent_stack", "stackHeight", 160, 0, -20, 180],
      ["immersion_coil", "coilDepth", 90, 0, -6, 78],
      ["immersion_coil", "coilSpan", 70, 9, 0, 88],
    ] as const)(
      "drags the %s %s grip and restores its value with undo",
      async (name, field, value, x, y, expected) => {
        const a: NewNode = {
          key: "a",
          position: { x: 300, y: 180 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name },
            orientation: "left",
            [field]: value,
          },
        };
        const s = await renderSchematic([a], [], ["a"]);
        await step("pointermove", body("a"), 0);
        const from = center(grip(field));
        await glide(body("a"), from, 0);
        expect(document.elementFromPoint(from.x, from.y)).toBe(grip(field));
        await drag(from, xy.translate(from, { x, y }));
        const stored = async () => (await s.stored()).nodes[0].config;
        await waitFor(async () =>
          expect(await stored()).toMatchObject({ [field]: expected }),
        );
        s.undo();
        await waitFor(async () =>
          expect(await stored()).toEqual(expect.objectContaining({ [field]: value })),
        );
      },
    );

    it("keeps the grip reachable when the shaft extends outside the saved frame", async () => {
      const a = mixer("a", 100, 1);
      if (a.config.variant === "symbol") a.config.shaftLength = 180;
      const s = await renderSchematic([a], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      expect(from.x).toBeGreaterThan(body("a").x + 100);
      await glide(body("a"), from, 0);
      expect(document.elementFromPoint(from.x, from.y)).toBe(grip("shaftLength"));
      await drag(from, { x: from.x - 30, y: from.y });
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 150 }),
      );
    });

    it("resizes a readout from the width that its longest name draws", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `names_${uuid.create()}`,
        entries: [
          { key: uuid.create(), name: "Open by hand at the local panel", value: 1 },
        ],
      });
      const node: NewNode = {
        key: "r",
        position: { x: 200, y: 200 },
        config: { variant: "readout", enumeration, inlineSize: 60, level: "h2" },
      };
      const s = await renderSchematic([node], [], ["r"]);
      const content = query(".pluto-readout__content") as HTMLElement;
      await waitFor(() => expect(content.offsetWidth).toBeGreaterThan(60));
      const width = content.offsetWidth;
      const from = grab("r", "right");
      const to = xy.translateX(from, 25);
      await drag(from, to);
      const moved = toFlow(to).x - toFlow(from).x;
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({
          inlineSize: Math.round(width + moved),
        }),
      );
    });

    it("keeps room for a full turn when shrinking a coil from its corner", async () => {
      const s = await renderSchematic(
        [
          {
            key: "coil",
            position: { x: 200, y: 200 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "immersion_coil" },
            },
          },
        ],
        [],
        ["coil"],
      );
      const from = grab("coil", "handle.bottom.right");
      await resizeTo(from, xy.translate(from, { x: -112, y: -112 }), "Scale · 28%");
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ scale: 0.28 }),
      );
    });

    it("snaps a scaled shaft to the pixel shown on the grip and undoes exactly", async () => {
      const s = await renderSchematic([mixer("a", 100, 1.25)], [], ["a"]);
      const zoom = new DOMMatrix(await zoomOut(body("a"), 20)).a;
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      const handle = grip("shaftLength");
      expect(handle.getAttribute("title")).toBeNull();
      fireEvent.pointerOver(handle, { pointerType: "mouse" });
      await waitFor(() =>
        expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 63 px"),
      );
      await step("pointerdown", from, 1);
      const to = { x: from.x + 10.2 * zoom, y: from.y };
      await glide(from, to, 1);
      expect(grip("shaftLength")).toBe(handle);
      expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 73 px");
      await step("pointerup", to, 0);
      const shaft = async () => (await s.stored()).nodes[0].config;
      await waitFor(async () =>
        expect(await shaft()).toMatchObject({ shaftLength: 73 / 1.25 }),
      );
      s.undo();
      await waitFor(async () =>
        expect(await shaft()).toMatchObject({ shaftLength: 50 }),
      );
    });

    it.each(["Escape", "pointercancel"])("restores the shaft on %s", async (cancel) => {
      const s = await renderSchematic([mixer("a", 100, 1)], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      fireEvent.pointerOver(grip("shaftLength"), { pointerType: "mouse" });
      await step("pointerdown", from, 1);
      await glide(from, { x: from.x + 20, y: from.y }, 1);
      expect(center(grip("shaftLength")).x).toBeCloseTo(from.x + 20);
      expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 70 px");
      if (cancel === "Escape") {
        await press("Escape");
        await step("pointerup", { x: from.x + 20, y: from.y }, 0);
      } else fireEvent.pointerCancel(window, { pointerId: 1 });
      await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
      await waitFor(() => expect(center(grip("shaftLength")).x).toBeCloseTo(from.x));
      expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 50 });
    });

    it("restores the shaft when editing ends during the drag", async () => {
      const s = await renderSchematic([mixer("a", 100, 1)], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      const to = { x: from.x + 20, y: from.y };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(center(grip("shaftLength")).x).toBeCloseTo(to.x);
      s.edit();
      await glide(to, { x: to.x + 20, y: to.y }, 1);
      await step("pointerup", { x: to.x + 20, y: to.y }, 0);
      expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 50 });
    });
  });

  describe("drag", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 300, y: 100 })];

    it("should take back a drag with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES, [], ["b"]);
      const from = body("b");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(200);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 300, y: 100 }],
        ]);
      });
    });

    it("reports the clamped field width without the Set button at either zoom", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 250, y: 200 },
            config: { variant: "setpoint", inlineSize: 100 },
          },
        ],
        [],
        ["a"],
      );
      const from = grab("a", "line.right");
      const large = await resizeTo(
        from,
        xy.translate(from, { x: 20, y: 0 }),
        "Width · 120 px",
      );
      await zoomOut(body("a"), 20);
      const zoomed = grab("a", "line.right");
      const small = await resizeTo(
        zoomed,
        xy.translate(zoomed, { x: -130, y: 0 }),
        "Width · 40 px",
      );
      expect(small).toBeCloseTo(large);
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ inlineSize: 40 }),
      );
    });

    it("should keep a sphere tank square when an edge is dragged", async () => {
      const dimensions = { width: 100, height: 100 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", shape: "sphere", dimensions },
          },
        ],
        [],
        ["t"],
      );
      const from = grab("t", "line.right");
      await drag(from, xy.translate(from, { x: 40, y: 0 }));
      await waitFor(async () => {
        const stored = schematic.tankNodeConfigZ.parse(
          (await s.stored()).nodes[0].config,
        );
        expect(stored.dimensions.width).toBeGreaterThan(dimensions.width);
        expect(stored.dimensions.height).toBe(stored.dimensions.width);
      });
    });

    it("should keep the bottom of a tank on legs where a tank with none keeps it", async () => {
      const dimensions = { width: 125, height: 200 };
      const tank = (key: string, x: number, legs: boolean): NewNode => ({
        key,
        position: { x, y: 100 },
        config: {
          variant: "tank",
          heads: "dished",
          dimensions,
          ...(legs ? { supports: "legs" } : {}),
        },
      });
      const s = await renderSchematic(
        [tank("t", 100, true), tank("u", 400, false)],
        [],
        ["t"],
      );
      // Each top edge passes the tank's least height.
      const from = grab("t", "line.top");
      await resizeTo(from, xy.translate(from, { x: 0, y: 400 }), "125 × 10 px");
      await tap(body("u"));
      await waitFor(() => grab("u", "line.top"));
      const bare = grab("u", "line.top");
      await drag(bare, xy.translate(bare, { x: 0, y: 400 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const bottom = (key: string): number => {
          const node = nodes.find((n) => n.key === key);
          if (node == null) throw new Error(`no ${key}`);
          const { height } = schematic.tankNodeConfigZ.parse(node.config).dimensions;
          expect(height).toBe(10);
          return node.position.y + height;
        };
        expect(bottom("t")).toBe(bottom("u"));
      });
    });

    it("should keep the bottom of a tank on legs when its top left corner keeps its aspect", async () => {
      const dimensions = { width: 125, height: 200 };
      const tank = (key: string, x: number, legs: boolean): NewNode => ({
        key,
        position: { x, y: 100 },
        config: {
          variant: "tank",
          heads: "dished",
          dimensions,
          ...(legs ? { supports: "legs" } : {}),
        },
      });
      const s = await renderSchematic(
        [tank("t", 100, true), tank("u", 400, false)],
        [],
        ["t"],
      );
      const corner = (key: string): xy.XY => {
        const c = center(
          query(
            `.react-flow__node[data-id="${key}"] .react-flow__resize-control.top.left`,
          ),
        );
        return { x: Math.round(c.x), y: Math.round(c.y) };
      };
      const from = corner("t");
      await drag(from, xy.translate(from, { x: 40, y: 40 }));
      await tap(body("u"));
      await waitFor(() => corner("u"));
      const bare = corner("u");
      await drag(bare, xy.translate(bare, { x: 40, y: 40 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const bottom = (key: string): number => {
          const node = nodes.find((n) => n.key === key);
          if (node == null) throw new Error(`no ${key}`);
          const { height } = schematic.tankNodeConfigZ.parse(node.config).dimensions;
          expect(height).toBeLessThan(dimensions.height);
          return node.position.y + height;
        };
        expect(Math.abs(bottom("t") - bottom("u"))).toBeLessThan(1);
      });
    });

    it("should take back a resize with a pause in one undo step", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", dimensions },
          },
        ],
        [],
        ["t"],
      );
      const from = center(
        query(
          `.react-flow__node[data-id="t"] .react-flow__resize-control.bottom.right`,
        ),
      );
      await pausedDrag(from, xy.translate(from, { x: 60, y: 60 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).not.toMatchObject({ dimensions });
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).toMatchObject({ dimensions });
      });
    });

    it("should end a resize when a lock from another client hides its controls", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", dimensions },
          },
          valve("b", { x: 400, y: 100 }),
        ],
        [],
        ["t"],
      );
      const CONTROL = `.react-flow__node[data-id="t"] .react-flow__resize-control`;
      const from = center(query(`${CONTROL}.bottom.right`));
      const to = xy.translate(from, { x: 60, y: 60 });
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      const dimensionsOf = async () =>
        schematic.tankNodeConfigZ.parse(
          (await s.stored()).nodes.find((n) => n.key === "t")?.config,
        ).dimensions;
      await waitFor(async () => expect(await dimensionsOf()).not.toEqual(dimensions));
      const resized = await dimensionsOf();
      const remote = createTestClient();
      await remote.schematics.retrieve(s.key);
      await act(async () => {
        await remote.schematics.dispatch(
          s.key,
          schematic.set({ path: ["nodes", "t", "locked"], value: true }),
        );
      });
      await waitFor(() => expect(document.querySelector(CONTROL)).toBeNull());
      // An edit while the pointer is still down, longer after the resize than the
      // window that joins edits, is not part of the resize.
      await act(async () => {
        await sleep.sleep(TimeSpan.milliseconds(600));
        await client.schematics.dispatch(
          s.key,
          schematic.setNodePosition({ key: "b", position: { x: 400, y: 300 } }),
        );
      });
      await step("pointerup", to, 0);
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")?.position).toEqual({ x: 400, y: 100 });
      });
      expect(await dimensionsOf()).toEqual(resized);
    });

    it("should take back a drag of a box selection with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES);
      await boxSelect("a", "b");
      const from = body("a");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.every((n) => n.position.y > 200)).toBe(true);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 300, y: 100 }],
        ]);
      });
    });
  });

  describe("channel drop", () => {
    const FAR = [valve("y", { x: 0, y: 0 }), valve("z", { x: 600, y: 402 })];
    const KEYS = new Set(FAR.map((n) => n.key));

    const createChannels = async (
      ...specs: Array<[suffix: string, dataType: DataType]>
    ): Promise<channel.Channel[]> => {
      const base = `drop_${uuid.create().slice(0, 8)}`;
      return await client.channels.create(
        specs.map(([suffix, dataType]) => ({
          name: `${base}${suffix}`,
          dataType,
          virtual: true,
        })),
      );
    };

    // made returns the nodes the drop made, from the top of the column down.
    const made = async (s: Rendered, count: number): Promise<schematic.Node[]> => {
      let nodes: schematic.Node[] = [];
      await waitFor(async () => {
        nodes = (await s.stored()).nodes.filter((n) => !KEYS.has(n.key));
        expect(nodes).toHaveLength(count);
      });
      return nodes.sort((a, b) => a.position.y - b.position.y);
    };

    const pane = (): xy.XY => center(query(".react-flow"));

    it("should make a readout at the pointer for a numeric channel, and select it", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const s = await renderSchematic(FAR);
      const at = toFlow(pane());
      await s.drop([ch.key], pane());
      const [node] = await made(s, 1);
      expect(xy.distance(node.position, at)).toBeLessThan(1);
      expect(node).toMatchObject({
        name: ch.name,
        config: { variant: "readout", channel: ch.key },
      });
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
    });

    it("should make one valve for a uint8 command and state pair", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const s = await renderSchematic(FAR);
      await s.drop([cmd.key, state.key], pane());
      const [node] = await made(s, 1);
      expect(node.name).toBe(state.name.replace(/_state$/, ""));
      expect(node.config).toMatchObject({
        variant: "symbol",
        spec: { type: "builtin", name: "gate_valve" },
        states: [
          {
            key: "active",
            source: { type: "channel", key: state.key, command: cmd.key },
          },
        ],
      });
    });

    it("should stack several channels in one column, in their order", async () => {
      const channels = await createChannels(
        ["_a", DataType.FLOAT32],
        ["_b", DataType.STRING],
        ["_c", DataType.FLOAT32],
      );
      const s = await renderSchematic(FAR);
      await s.drop(
        channels.map((c) => c.key),
        pane(),
      );
      const nodes = await made(s, 3);
      expect(nodes.map((n) => n.config)).toMatchObject(
        channels.map((c) => ({ variant: "readout", channel: c.key })),
      );
      expect(new Set(nodes.map((n) => n.position.x)).size).toBe(1);
      await waitFor(() => {
        const boxes = nodes.map((n) => boxOf(n.key));
        for (let i = 1; i < boxes.length; i++)
          expect(box.top(boxes[i])).toBeGreaterThan(box.bottom(boxes[i - 1]));
      });
    });

    it("should take back a drop of several channels in one undo step", async () => {
      const channels = await createChannels(
        ["_a", DataType.FLOAT32],
        ["_b", DataType.FLOAT32],
      );
      const s = await renderSchematic(FAR);
      await s.drop(
        channels.map((c) => c.key),
        pane(),
      );
      await made(s, 2);
      s.undo();
      await made(s, 0);
    });

    it("should bind a symbol that the channels drop on, and select it", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const s = await renderSchematic(FAR);
      await s.drop([state.key, cmd.key], body("y"));
      await waitFor(async () => {
        const node = (await s.stored()).nodes.find((n) => n.key === "y");
        expect(node?.config).toMatchObject({
          states: [
            {
              key: "active",
              source: { type: "channel", key: state.key, command: cmd.key },
            },
          ],
        });
      });
      expect((await s.stored()).nodes).toHaveLength(FAR.length);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual(["y"]),
      );
    });

    it.each([
      { how: "duplicate", copy: pressDuplicate },
      { how: "paste", copy: copyAndPaste },
    ])("should keep the channels of a bound valve on a $how", async ({ copy }) => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const states = [
        {
          key: "active",
          source: { type: "channel" as const, key: state.key, command: cmd.key },
        },
      ];
      const bound: NewNode = {
        key: "a",
        position: { x: 102, y: 102 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          orientation: "left",
          states,
        },
      };
      const s = await renderSchematic([bound], [], ["a"]);
      focusCanvas();
      await copy();
      const copied = (await nodesOf(s, 2)).find((n) => n.key !== "a");
      expect(copied?.config).toMatchObject({ states });
    });

    it("should bind a symbol in the selection box that the channels drop on", async () => {
      const [cmd, state] = await createChannels(
        ["_cmd", DataType.UINT8],
        ["_state", DataType.UINT8],
      );
      const nodes = [valve("y", { x: 100, y: 100 }), valve("z", { x: 300, y: 100 })];
      const s = await renderSchematic(nodes);
      await boxSelect("y", "z");
      await s.drop([state.key, cmd.key], body("z"));
      await waitFor(async () => {
        const node = (await s.stored()).nodes.find((n) => n.key === "z");
        expect(node?.config).toMatchObject({
          states: [
            {
              key: "active",
              source: { type: "channel", key: state.key, command: cmd.key },
            },
          ],
        });
      });
      expect((await s.stored()).nodes).toHaveLength(nodes.length);
    });

    it("should make a symbol when the channel does not fit the symbol under it", async () => {
      const [ch] = await createChannels(["", DataType.STRING]);
      const s = await renderSchematic(FAR);
      await s.drop([ch.key], body("y"));
      const [node] = await made(s, 1);
      expect(node.config).toMatchObject({ variant: "readout", channel: ch.key });
      const y = (await s.stored()).nodes.find((n) => n.key === "y");
      expect(y?.config).toMatchObject({ states: [] });
    });

    it.each([DataType.FLOAT32, DataType.STRING])(
      "should give a readout a %s channel that drops on it, and keep the rest",
      async (dataType) => {
        const [first, next] = await createChannels(
          ["_a", DataType.UINT8],
          ["_b", dataType],
        );
        const s = await renderSchematic([
          {
            key: "r",
            position: { x: 200, y: 200 },
            config: { variant: "readout", channel: first.key, units: "psi" },
          },
        ]);
        await s.drop([next.key], body("r"));
        await waitFor(async () =>
          expect((await s.stored()).nodes[0].config).toMatchObject({
            variant: "readout",
            channel: next.key,
            units: "psi",
          }),
        );
        expect((await s.stored()).nodes).toHaveLength(1);
      },
    );

    it("should put a symbol that channels make inside a container in it", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const container: NewNode = {
        key: "c",
        position: { x: 150, y: 100 },
        zIndex: -1,
        config: {
          variant: "group_box",
          wall: {
            kind: "sealed",
            outline: { type: "builtin", name: "outline_can" },
            dimensions: { width: 300, height: 200 },
          },
        },
      };
      const s = await renderSchematic([...FAR, container]);
      await s.drop([ch.key], center(query('.react-flow__node[data-id="c"]')));
      await waitFor(async () => {
        const nodes = (await s.stored()).nodes.filter(
          (n) => !KEYS.has(n.key) && n.key !== "c",
        );
        expect(nodes).toHaveLength(1);
        expect(nodes[0]).toMatchObject({ config: { variant: "readout" }, parent: "c" });
      });
    });

    describe("in view mode", () => {
      // A refused drop sends nothing, so the specs wait for a send that never comes.
      const settle = async (): Promise<void> =>
        await act(async () => await sleep.sleep(TimeSpan.milliseconds(500)));

      it("should add no symbol for channels dropped on the canvas", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drop([ch.key], pane());
        await settle();
        expect(document.querySelectorAll(".react-flow__node")).toHaveLength(FAR.length);
        expect((await s.stored()).nodes).toHaveLength(FAR.length);
      });

      it("should bind no channel to a symbol that the channels drop on", async () => {
        const [cmd, state] = await createChannels(
          ["_cmd", DataType.UINT8],
          ["_state", DataType.UINT8],
        );
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drop([state.key, cmd.key], body("y"));
        await settle();
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "y")?.config).toMatchObject({ states: [] });
      });

      it("should add no symbol dropped from the symbol list", async () => {
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.haul(
          [
            Schematic.createHaulItem({
              key: uuid.create(),
              config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
            }),
          ],
          pane(),
        );
        await settle();
        expect(document.querySelectorAll(".react-flow__node")).toHaveLength(FAR.length);
        expect((await s.stored()).nodes).toHaveLength(FAR.length);
      });
    });

    describe("highlight", () => {
      const canvas = (): Element => query(".react-flow");

      it("should mark the canvas as a drop target while channels drag in edit mode", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR);
        expect(canvas()).not.toHaveAttribute("data-droppable");
        await s.drag([ch.key]);
        expect(canvas()).toHaveAttribute("data-droppable");
        fireEvent.dragEnter(canvas());
        expect(canvas()).toHaveAttribute("data-drag-over");
      });

      it("should not mark the canvas while channels drag in view mode", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        const s = await renderSchematic(FAR, [], [], { editable: false });
        await s.drag([ch.key]);
        expect(canvas()).not.toHaveAttribute("data-droppable");
      });

      it("should paint the highlight where the canvas is empty", async () => {
        const [ch] = await createChannels(["", DataType.FLOAT32]);
        // The highlight tokens resolve on the document root, so the theme goes there.
        const root = document.documentElement;
        onTestFinished(() => LyraCSS.removeVars(root, "--pluto"));
        LyraCSS.applyVars(
          root,
          Theming.toCSSVars(Theming.themeZ.parse(Theming.SYNNAX_LIGHT)),
        );
        const s = await renderSchematic(FAR);
        const at = pane();
        const points = Array.from({ length: 25 }, (_, i) =>
          xy.translate(at, { x: (i % 5) * 3, y: Math.floor(i / 5) * 3 }),
        );
        const before = await pixels(points);
        await s.drag([ch.key]);
        fireEvent.dragEnter(canvas());
        const after = await pixels(points);
        // A dot of the grid draws over the highlight, so only most points change.
        const changed = after.filter(
          (c, i) => Math.hypot(...c.map((v, j) => v - before[i][j])) > 8,
        );
        expect(changed.length).toBeGreaterThan(points.length / 2);
      });
    });

    it("should give the canvas the focus, so Control+D copies what the drop made", async () => {
      const [ch] = await createChannels(["", DataType.FLOAT32]);
      const s = await renderSchematic(FAR);
      screen.getByText("Add part").focus();
      await s.drop([ch.key], pane());
      const [node] = await made(s, 1);
      await waitFor(() =>
        expect(s.onSelectionChange.mock.lastCall?.[0]).toEqual([node.key]),
      );
      await pressDuplicate();
      await made(s, 2);
    });
  });

  it("should close up the pipe through a deleted symbol", async () => {
    const s = await renderSchematic(
      [
        valve("a", { x: 100, y: 100 }),
        valve("m", { x: 330, y: 100 }),
        valve("b", { x: 600, y: 100 }),
      ],
      [pipe("e1", ["a", "2"], ["m", "1"]), pipe("e2", ["m", "2"], ["b", "1"])],
      ["m"],
    );
    fireEvent.contextMenu(query('.react-flow__node[data-id="m"]'));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
    );
    await waitFor(async () => {
      const { nodes, edges } = await s.stored();
      expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b"]);
      expect(ends(edges)).toEqual(["a:2>b:1"]);
    });
  });

  it("should carry the corners of a pipe between symbols that move together", async () => {
    const s = await renderSchematic(
      [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
      [
        pipe("e", ["a", "2"], ["b", "1"], {
          bends: [
            { x: 300, y: 118 },
            { x: 300, y: 318 },
          ],
        }),
      ],
      ["a", "b"],
    );
    const before = pointsOf("e");
    const from = body("a");
    const to = xy.translate(from, { x: 40, y: 30 });
    await step("pointerdown", from, 1);
    await glide(from, to, 1);
    const moved = xy.sub(body("a"), from);
    expect(moved.x).toBeGreaterThan(0);
    const during = pointsOf("e");
    before.slice(1, -1).forEach((p, i) => {
      expect(during[i + 1].x).toBeCloseTo(p.x + moved.x);
      expect(during[i + 1].y).toBeCloseTo(p.y + moved.y);
    });
    await step("pointerup", to, 0);
    await waitFor(async () => {
      const { nodes, edges } = await s.stored();
      const by = xy.sub(nodes.find((n) => n.key === "a")!.position, { x: 100, y: 100 });
      expect(by).toEqual(moved);
      expect(edges[0].config.bends).toEqual([
        { x: 300 + by.x, y: 118 + by.y },
        { x: 300 + by.x, y: 318 + by.y },
      ]);
    });
  });

  describe("while the pointer moves", () => {
    const NODES: NewNode[] = [
      { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
      { ...valve("a", { x: 100, y: 100 }), parent: "g" },
      { ...valve("b", { x: 260, y: 160 }), parent: "g" },
      junction("j", { x: 440, y: 200 }),
      valve("c", { x: 560, y: 300 }),
      tank("t", { x: 560, y: 60 }, { n: { edge: "left", at: 0.5, blind: false } }),
    ];
    const EDGES = [
      pipe("in group", ["a", "2"], ["b", "1"]),
      pipe("out of group", ["b", "2"], ["j", "1"]),
      pipe("tee to valve", ["j", "4"], ["c", "1"]),
      pipe("tee to tank", ["j", "2"], ["t", "n"]),
    ];

    const lineEnd = (key: string): xy.XY => pointsOf(key).slice(-1)[0];

    // The lines at a tee meet in one point, which can leave its center to keep a line
    // straight.
    const end = ({ node, param }: schematic.Handle): xy.XY =>
      node === "j" ? lineEnd("out of group") : port(node, param);

    // The visible line can end short of the handle, as at the face of a tank.
    const DRAWN_REACH = 10;

    /** strays names each line whose press zone or visible line does not end on the
     * symbols it joins, with how far off each one ends. */
    const strays = (): string[] => {
      expect(xy.distance(lineEnd("out of group"), body("j"))).toBeLessThan(DRAWN_REACH);
      const visible = Array.from(
        document.querySelectorAll<SVGPathElement>(`.${CSS.B("lines")} path`),
        pointsIn,
      );
      return EDGES.flatMap(({ key, source, target }) => {
        const [from, to] = [end(source), end(target)];
        const off = (l: xy.XY[]): number =>
          Math.max(xy.distance(l[0], from), xy.distance(l[l.length - 1], to));
        const press = off(pointsOf(key));
        const drawn = Math.min(...visible.map(off));
        if (press < 1 && drawn < DRAWN_REACH) return [];
        return `${key}: press zone ${press} px off, visible line ${drawn} px off`;
      });
    };

    const linesOf = (): xy.XY[][] => EDGES.map(({ key }) => pointsOf(key));

    it.each<[string, string[], () => xy.XY]>([
      ["one symbol", [], () => body("c")],
      ["a group", ["g"], () => body("a")],
      ["two symbols with a line between them", ["j", "c"], () => body("c")],
      ["a tee", ["j"], () => body("j")],
      ["a tank by its corner", ["t"], () => grab("t", "bottom.right")],
    ])("should keep each line on its symbols while %s moves", async (_, keys, grip) => {
      await renderSchematic(NODES, EDGES, keys);
      expect(strays()).toEqual([]);
      const start = grip();
      await step("pointerdown", start, 1);
      const moves = [
        { x: 10, y: 5 },
        { x: 40, y: 20 },
        { x: 40, y: 60 },
        { x: 90, y: 60 },
      ].map((move) => xy.translate(start, move));
      const lines: xy.XY[][][] = [];
      for (const move of moves) {
        await step("pointermove", move, 1);
        expect(strays()).toEqual([]);
        lines.push(linesOf());
      }
      expect(lines[3]).not.toEqual(lines[0]);
      // The lines take the same paths when the symbols come back.
      await step("pointermove", moves[0], 1);
      expect(linesOf()).toEqual(lines[0]);
      await step("pointermove", moves[3], 1);
      await step("pointerup", moves[3], 0);
      expect(strays()).toEqual([]);
    });
  });

  describe("work", () => {
    const PAIRS = 10;
    const SIZES = [PAIRS, 2 * PAIRS];

    /** pairs returns count pairs of valves with a pipe in each, in columns of ten. */
    const pairs = (count: number): [NewNode[], NewEdge[]] => {
      const at = (i: number): xy.XY => ({
        x: 20 + 480 * Math.floor(i / PAIRS),
        y: 10 + 55 * (i % PAIRS),
      });
      const indexes = Array.from({ length: count }, (_, i) => i);
      return [
        indexes.flatMap((i) => [
          valve(`a${i}`, at(i)),
          valve(`b${i}`, xy.translate(at(i), { x: 250, y: 0 })),
        ]),
        indexes.map((i) => pipe(`p${i}`, [`a${i}`, "2"], [`b${i}`, "1"])),
      ];
    };

    interface Work {
      /** The symbols and pipes whose elements changed. */
      changed: string[];
      /** How many elements changed, in the drawings of the pipes too. */
      elements: number;
      /** How many times the code read the box of an element. */
      reads: number;
    }

    const workOf = async (act: () => Promise<void>): Promise<Work> => {
      const changed = new Set<string>();
      const elements = new Set<Node>();
      const note = (records: MutationRecord[]): void =>
        records.forEach(({ target }) => {
          elements.add(target);
          const el = target instanceof Element ? target : target.parentElement;
          const part = el?.closest(".react-flow__node, .react-flow__edge");
          const key = part?.getAttribute("data-id");
          if (key != null) changed.add(key);
        });
      const observer = new MutationObserver(note);
      observer.observe(query(".react-flow"), {
        subtree: true,
        childList: true,
        attributes: true,
        characterData: true,
      });
      const spy = vi.spyOn(Element.prototype, "getBoundingClientRect");
      try {
        await act();
        note(observer.takeRecords());
        return {
          changed: [...changed].sort(),
          elements: elements.size,
          reads: spy.mock.calls.length,
        };
      } finally {
        spy.mockRestore();
        observer.disconnect();
      }
    };

    it.each(SIZES)(
      "should change only the symbol that moves and its pipe among %d pairs",
      async (count) => {
        await renderSchematic(...pairs(count));
        const from = body("a4");
        await step("pointerdown", from, 1);
        const { changed, elements, reads } = await workOf(
          async () => await glide(from, xy.translate(from, { x: 32, y: 16 }), 1),
        );
        expect(changed).toEqual(["a4", "p4"]);
        expect(elements).toBeLessThanOrEqual(8);
        // Two for each move, however large the schematic is.
        expect(reads).toBeLessThanOrEqual(16);
        await step("pointerup", xy.translate(from, { x: 32, y: 16 }), 0);
      },
    );

    it.each(SIZES)("should change no symbol to zoom among %d pairs", async (count) => {
      await renderSchematic(...pairs(count));
      const { changed, elements, reads } = await workOf(async () => {
        await zoomOut({ x: 480, y: 580 }, 20);
        await step("pointermove", { x: 481, y: 580 }, 0);
      });
      expect(changed).toEqual([]);
      expect(elements).toBeLessThanOrEqual(4);
      expect(reads).toBeLessThanOrEqual(4);
    });
  });

  describe("live values", () => {
    const createChannel = async (): Promise<channel.Key> => {
      const { key } = await client.channels.create({
        name: `live_${uuid.create().replaceAll("-", "_")}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      return key;
    };

    interface Drawn {
      texts: Record<string, xy.XY>;
      rects: box.Box[];
    }

    interface Live {
      pressure: (v: number) => void;
      level: (v: number) => void;
      /** Makes the changes, then returns what the canvas draws, in screen pixels. */
      drawn: (change: () => void) => Promise<Drawn>;
    }

    const renderLive = async (selected: string[] = []): Promise<Live> => {
      const recorder = canvasTest.record();
      const { factory, sources } = TelemTest.createChannels();
      const pressure = await createChannel();
      const level = await createChannel();
      await renderSchematic(
        [
          {
            key: "r",
            position: { x: 100, y: 100 },
            config: { variant: "readout", channel: pressure },
          },
          {
            key: "t",
            position: { x: 500, y: 100 },
            config: {
              variant: "tank",
              dimensions: { width: 120, height: 180 },
              channel: level,
            },
          },
        ],
        [],
        selected,
        { recorder, telemFactories: [factory] },
      );
      const set = (key: channel.Key, v: number): void => {
        const source = sources.get(key);
        assert(source != null, "nothing reads the channel");
        source.setValue(v);
      };
      return {
        pressure: (v) => set(pressure, v),
        level: (v) => set(level, v),
        drawn: async (change) => {
          recorder.renderLast(diagram.Diagram.TYPE);
          recorder.clear();
          await act(async () => {
            change();
            await frame();
            await frame();
          });
          recorder.renderLast(diagram.Diagram.TYPE);
          const texts: Drawn["texts"] = {};
          const rects: Drawn["rects"] = [];
          [recorder.upper2d, recorder.lower2d].forEach(({ calls }) =>
            canvasTest.replayTransforms(calls).draws.forEach((draw) => {
              const transform = new DOMMatrix(draw.transform);
              const at = (x: number, y: number): xy.XY =>
                xy.construct(new DOMPoint(x, y).matrixTransform(transform));
              if (draw.op === "fillText") {
                const [text, x, y] = draw.args as [string, number, number];
                texts[text] = at(x, y);
              } else if (draw.op === "rect") {
                const [x, y, width, height] = draw.args as number[];
                rects.push(box.construct(at(x, y), at(x + width, y + height)));
              }
            }),
          );
          return { texts, rects };
        },
      };
    };

    const boxOf = (node: string): box.Box =>
      box.construct(query(`.react-flow__node[data-id="${node}"]`));

    it.each<[string, string[], () => Promise<void>]>([
      ["after it opens", [], async () => {}],
      [
        "after a drag",
        [],
        async () => {
          await drag(body("r"), xy.translate(body("r"), { x: 60, y: 90 }));
          await drag(body("t"), xy.translate(body("t"), { x: -80, y: 40 }));
        },
      ],
      [
        "after a zoom",
        [],
        async () => {
          await zoomOut({ x: 400, y: 400 });
        },
      ],
      [
        "after a resize",
        ["t"],
        async () => {
          const corner = grab("t", "bottom.right");
          await drag(corner, xy.translate(corner, { x: 60, y: 80 }));
        },
      ],
    ])("should draw inside their symbols %s", async (_, selected, change) => {
      const live = await renderLive(selected);
      await change();
      const { texts, rects } = await live.drawn(() => {
        live.pressure(42);
        live.level(25);
      });
      expect(Object.keys(texts)).toEqual(["42.00"]);
      expect(box.contains(boxOf("r"), texts["42.00"])).toBe(true);
      const tank = boxOf("t");
      expect(rects.length).toBeGreaterThan(0);
      rects.forEach((rect) => expect(box.contains(tank, rect)).toBe(true));
      const level = rects[rects.length - 1];
      expect(box.height(level) / box.height(tank)).toBeCloseTo(0.25, 1);
      expect(box.bottom(tank) - box.bottom(level)).toBeLessThan(5);
    });

    it("should draw again only the symbol whose value changes", async () => {
      const live = await renderLive();
      await live.drawn(() => {
        live.pressure(42);
        live.level(25);
      });
      expect(await live.drawn(() => live.pressure(43))).toEqual({
        texts: { "43.00": expect.anything() },
        rects: [],
      });
      const { texts, rects } = await live.drawn(() => live.level(50));
      expect(texts).toEqual({});
      expect(rects.length).toBeGreaterThan(0);
    });
  });

  describe("groups", () => {
    const { PADDING } = Schematic.Node.GroupBox;
    const NODES: NewNode[] = [
      { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
      { ...valve("a", { x: 100, y: 100 }), parent: "g" },
      { ...valve("b", { x: 300, y: 100 }), parent: "g" },
    ];
    const EDGES = [pipe("p", ["a", "2"], ["b", "1"])];

    const positions = async (s: Rendered): Promise<Record<string, xy.XY>> =>
      Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n.position]));

    const LOCKED_B = NODES.map((n) => (n.key === "b" ? { ...n, locked: true } : n));
    // A drag of member a moves a, b, and the group box g by the same offset.
    const expectGroupMovesOnDrag = async (s: Rendered): Promise<void> => {
      const from = body("a");
      await drag(from, xy.translate(from, { x: 60, y: 40 }));
      await waitFor(async () => {
        const at = await positions(s);
        const by = xy.sub(at.a, { x: 100, y: 100 });
        expect(by.x).toBeGreaterThan(0);
        expect(xy.sub(at.b, { x: 300, y: 100 })).toEqual(by);
        expect(xy.sub(at.g, { x: 80, y: 60 })).toEqual(by);
      });
    };

    const FOCUSED = CSS.BEM("schematic", "node", "focused");
    const focused = (key: string): boolean =>
      document.querySelector(`.react-flow__node[data-id="${key}"] > .${FOCUSED}`) !=
      null;

    it("should select a group and the lines it holds on a click of a member", async () => {
      await renderSchematic(NODES, EDGES);
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a", "b", "g", "p"]);
      // The group box is the one outline. The spec reads the ring by its offset, which
      // takes no theme token.
      const ring = (key: string): string =>
        getComputedStyle(query(`.react-flow__node[data-id="${key}"]`)).outlineOffset;
      expect(ring("g")).toBe("2px");
      expect(ring("a")).toBe("0px");
    });

    it("should select a pasted group with the line it holds", async () => {
      const s = await renderSchematic(NODES, EDGES, ["a", "b", "g", "p"]);
      focusCanvas();
      await copyAndPaste();
      let pasted: string[] = [];
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        pasted = [...nodes, ...edges]
          .map(({ key }) => key)
          .filter((key) => !["a", "b", "g", "p"].includes(key))
          .sort();
        expect(pasted).toHaveLength(4);
      });
      await waitFor(() =>
        expect([...(s.onSelectionChange.mock.lastCall?.[0] ?? [])].sort()).toEqual(
          pasted,
        ),
      );
    });

    it("should move the whole group on a drag of a member", async () => {
      const s = await renderSchematic(NODES, EDGES);
      await expectGroupMovesOnDrag(s);
    });

    it("should move the whole group on a drag of a member selected without it", async () => {
      const s = await renderSchematic(NODES, EDGES, ["a"]);
      await expectGroupMovesOnDrag(s);
    });

    it("should keep a locked member out of its group on a delete of the group", async () => {
      const s = await renderSchematic(LOCKED_B, EDGES);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => n.key)).toEqual(["b"]);
        expect(nodes[0].parent).toBeUndefined();
      });
    });

    it("should move a locked member with its group on a drag of the group", async () => {
      const s = await renderSchematic(LOCKED_B, EDGES);
      await expectGroupMovesOnDrag(s);
    });

    it("should move a member alone after a double-click, and fit the box to it", async () => {
      const s = await renderSchematic(NODES, EDGES);
      fireEvent.dblClick(query('.react-flow__node[data-id="a"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["a"]));
      expect(focused("g")).toBe(true);
      const from = body("a");
      await drag(from, xy.translate(from, { x: -60, y: 0 }));
      await waitFor(async () => {
        const at = await positions(s);
        expect(at.a.x).toBeLessThan(100);
        expect(at.b).toEqual({ x: 300, y: 100 });
        expect(at.g).toEqual({ x: at.a.x - PADDING, y: 60 });
      });
    });

    it("should select the whole group and leave it on Escape", async () => {
      await renderSchematic(NODES, EDGES);
      fireEvent.dblClick(query('.react-flow__node[data-id="a"]'));
      await waitFor(() => expect(focused("g")).toBe(true));
      await act(async () => {
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
        fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
      });
      await waitFor(() => expect(selectedKeys()).toEqual(["a", "b", "g", "p"]));
      expect(focused("g")).toBe(false);
    });

    it("should take only the junction on a press of its tee", async () => {
      await renderSchematic(
        [
          { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
          { ...valve("a", { x: 100, y: 100 }), parent: "g" },
          { ...junction("j", { x: 300, y: 118 }), parent: "g" },
          { ...valve("b", { x: 500, y: 100 }), parent: "g" },
        ],
        [pipe("aj", ["a", "2"], ["j", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      await tap(center(query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`)));
      expect(selectedKeys()).toEqual(["j"]);
    });

    it("should move only the junction on a drag of its tee", async () => {
      const s = await renderSchematic(
        [
          { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
          { ...valve("a", { x: 100, y: 100 }), parent: "g" },
          { ...junction("j", { x: 300, y: 118 }), parent: "g" },
          { ...valve("b", { x: 500, y: 100 }), parent: "g" },
        ],
        [pipe("aj", ["a", "2"], ["j", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      const from = center(query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`));
      await drag(from, xy.translate(from, { x: 0, y: 60 }));
      await waitFor(async () => {
        const at = await positions(s);
        expect(at.j.y).toBeGreaterThan(118 - 16);
        expect(at.a).toEqual({ x: 100, y: 100 });
        expect(at.b).toEqual({ x: 500, y: 100 });
      });
    });
  });

  describe("symbol bounds", () => {
    const at = '.react-flow__node[data-id="a"]';
    const control = (corner: string): Element =>
      query(`${at} .react-flow__resize-control.${corner}`);
    const grip = (corner: string): xy.XY => center(control(corner));
    const symbol = (
      name: string,
      orientation: location.Outer = "left",
      scale = 1,
      mirrored = false,
    ): NewNode => ({
      key: "a",
      position: { x: 200, y: 180 },
      config: {
        variant: "symbol",
        spec: { type: "builtin", name },
        orientation,
        scale,
        mirrored,
      },
    });

    it.each(["pressure_transmitter", "flowmeter_turbine"])(
      "should pass a press through the empty half below a %s",
      async (name) => {
        await renderSchematic([symbol(name)]);
        const drawing = query(`${at} .pluto-symbol__drawing`).getBoundingClientRect();
        const hit = (y: number) =>
          document.elementFromPoint(drawing.x + drawing.width / 2, y)?.closest(at);
        expect(hit(drawing.bottom - 5)).toBeNull();
        expect(hit(drawing.top + 8)).toBeTruthy();
        await tap(center(query(`${at} .pluto-grid__bounds`)));
        expect(selectedKeys()).toEqual(["a"]);
        expect(hit(drawing.bottom - 5)).toBeNull();
      },
    );

    it("should keep the full box when a transmitter becomes a custom symbol", async () => {
      const data = Schematic.Node.BUILTINS.get("pressure_transmitter");
      assert(data != null);
      const { key } = await client.schematics.symbols.create({
        name: `transmitter_${uuid.create()}`,
        data,
      });
      await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: { variant: "symbol", spec: { type: "custom", key } },
          },
        ],
        [],
        ["a"],
      );
      const drawing = query(`${at} .pluto-symbol__drawing`).getBoundingClientRect();
      expect(Math.abs(grip("bottom.right").y - drawing.bottom)).toBeLessThan(2);
    });

    it.each(["ball_valve_manual", "check_valve"])(
      "should take a press in the %s frame while editing",
      async (name) => {
        await renderSchematic([symbol(name)]);
        const node = query(at).getBoundingClientRect();
        await tap({ x: node.left + 3, y: node.top + 3 });
        expect(selectedKeys()).toEqual(["a"]);
      },
    );

    it("should place the lower grips beside the bare impulse tubes", async () => {
      await renderSchematic([symbol("differential_pressure_transmitter")], [], ["a"]);
      const bottom = grip("bottom.right").y;
      expect(bottom - port("a", "2").y).toBeLessThan(4);
    });

    it.each([
      ["left", 1, false, 2, 0],
      ["left", 1, false, 1, 4],
      ["left", 1, false, 4, 4],
      ["right", 0.6, true, 4, 4],
      ["bottom", 1, false, 2, 2],
      ["top", 0.6, true, 4, 1],
      ["bottom", 0.35, false, 0, 4],
    ] as const)(
      "should match separate differential ports (%s, %s, mirror %s, widths %s/%s)",
      async (orientation, scale, mirrored, first, second) => {
        const node = symbol(
          "differential_pressure_transmitter",
          orientation,
          scale,
          mirrored,
        );
        const upright = orientation === "top" || orientation === "bottom";
        const around = (offset: number): xy.XY =>
          upright
            ? { x: 201 + 54 * scale, y: 181 + 20.7 * scale + offset }
            : { x: 201 + 20.7 * scale + offset, y: 181 + 54 * scale };
        const line = (strokeWidth: number): Partial<schematic.EdgeConfig> =>
          strokeWidth === 0 ? { variant: "connection" } : { strokeWidth };
        await renderSchematic(
          [node, junction("b", around(-90)), junction("c", around(90))],
          [
            pipe("first", ["b", upright ? "3" : "2"], ["a", "1"], line(first)),
            pipe("second", ["a", "2"], ["c", upright ? "4" : "1"], line(second)),
          ],
        );
        // The visible pipe can extend past the route used for picking the edge.
        const cores = document.querySelectorAll<SVGPathElement>(".pluto-lines__core");
        expect(cores).toHaveLength(Number(first > 0) + Number(second > 0));
        const wall = query(`${at} .pluto--solid`);
        const bore = query(`${at} .pluto-sensor__tube`).nextElementSibling;
        assert(wall instanceof SVGPathElement && bore instanceof SVGPathElement);
        for (const [i, width] of [first, second].entries()) {
          if (width === 0) continue;
          const handle = port("a", String(i + 1));
          const core = Array.from(cores).find((path) => {
            const matrix = path.getScreenCTM();
            assert(matrix != null);
            return [0, path.getTotalLength()].some((length) =>
              near(path.getPointAtLength(length).matrixTransform(matrix), handle),
            );
          });
          assert(core != null);
          const half = Number(core.getAttribute("stroke-width")) / 2;
          for (const [path, radius] of [
            [wall, half + Tube.WALL],
            [bore, half],
          ] as const) {
            const inverse = path.getScreenCTM()?.inverse();
            for (const sign of [-1, 1]) {
              const inside = (depth: number): boolean => {
                const x = handle.x + (upright ? sign * depth : 0);
                const y = handle.y + (upright ? 0 : sign * depth);
                return path.isPointInFill(new DOMPoint(x, y).matrixTransform(inverse));
              };
              expect(inside(radius - 0.2)).toBe(true);
              expect(inside(radius + 0.2)).toBe(false);
            }
          }
        }
      },
    );

    const resize = async (
      s: Rendered,
      node: NewNode,
      scale: number,
      moving: string,
      fixed: string,
    ): Promise<void> => {
      const before = grip(fixed);
      const from = grip(moving);
      expect(document.elementFromPoint(from.x, from.y)).toBe(control(moving));
      const shrink = moving === "line.bottom";
      const axis = shrink ? "y" : "x";
      const delta = shrink
        ? { x: 0, y: -24 }
        : { x: moving.endsWith("right") ? 24 : -24, y: 0 };
      const half = xy.translate(from, xy.scale(delta, 0.5));
      const to = xy.translate(from, delta);
      const expectGrips = (at: xy.XY): void => {
        expect(Math.abs(grip(moving)[axis] - at[axis])).toBeLessThan(1.5);
        expect(xy.distance(grip(fixed), before)).toBeLessThan(0.1);
      };
      await step("pointerdown", from, 1);
      await step("pointermove", half, 1);
      expectGrips(half);
      await glide(half, to, 1);
      expectGrips(to);
      await step("pointerup", to, 0);
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).not.toMatchObject({ scale }),
      );
      s.undo();
      await waitFor(async () => {
        const restored = (await s.stored()).nodes[0];
        expect(restored.config).toMatchObject({ scale });
        expect(restored.position).toEqual(node.position);
      });
    };

    it.each([
      [
        "differential_pressure_transmitter",
        "left",
        1,
        false,
        "bottom.right",
        "top.left",
      ],
      [
        "differential_pressure_transmitter",
        "bottom",
        1,
        true,
        "top.left",
        "bottom.right",
      ],
      [
        "differential_pressure_transmitter",
        "right",
        1.25,
        false,
        "line.bottom",
        "top.left",
      ],
      ["flame_arrestor", "left", 1, false, "bottom.right", "top.left"],
      ["flowmeter_turbine", "left", 0.5, false, "top.left", "bottom.right"],
      ["flowmeter_venturi", "top", 0.35, true, "top.right", "bottom.left"],
    ] as const)(
      "should hold the opposite grip on a connected %s facing %s at scale %s",
      async (name, orientation, scale, mirrored, moving, fixed) => {
        const node = symbol(name, orientation, scale, mirrored);
        const s = await renderSchematic(
          [node, valve("b", { x: 50, y: 210 })],
          [pipe("p", ["b", "2"], ["a", "1"], { strokeWidth: 2 })],
          ["a"],
        );
        await resize(s, node, scale, moving, fixed);
      },
    );

    it.each([
      ["pressure_transmitter", "left", 1, false, "top.left", "bottom.right"],
      ["pressure_transmitter", "bottom", 1.5, true, "bottom.left", "top.right"],
      ["flowmeter_turbine", "top", 1.25, true, "top.right", "bottom.left"],
      ["ball_valve_manual", "right", 0.85, false, "bottom.right", "top.left"],
    ] as const)(
      "should fit the grips to %s facing %s at scale %s and hold the opposite corner",
      async (name, orientation, scale, mirrored, moving, fixed) => {
        const node = symbol(name, orientation, scale, mirrored);
        const s = await renderSchematic([node], [], ["a"]);
        const rect = query(`${at} .pluto-symbol__drawing > g`).getBoundingClientRect();
        const first = grip("top.left");
        const last = grip("bottom.right");
        // The tap stops at the wall, but the pipe runs through the transmitter.
        const axis = xy.scale(xy.translate(port("a", "1"), port("a", "2")), 0.5);
        const half = 5 * scale;
        for (const gap of [
          Math.min(rect.left, axis.x - half) - first.x,
          Math.min(rect.top, axis.y - half) - first.y,
          last.x - Math.max(rect.right, axis.x + half),
          last.y - Math.max(rect.bottom, axis.y + half),
        ]) {
          expect(gap).toBeGreaterThanOrEqual(-1);
          expect(gap).toBeLessThan(5 * scale);
        }
        await resize(s, node, scale, moving, fixed);
      },
    );
  });

  describe("selection clicks", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 300, y: 100 })];

    it("should keep only the item a click in the box lands on", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a"]);
      expect(document.querySelector(".react-flow__nodesselection-rect")).toBeNull();
    });

    it("should take an item out of the box on a Shift-click", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(body("b"), { shiftKey: true });
      expect(selectedKeys()).toEqual(["a"]);
    });

    it("should show edit controls only while one item is selected", async () => {
      const controls = (): number =>
        document.querySelectorAll(
          [
            ".react-flow__resize-control",
            ".pluto-grid__rotate",
            `[${Schematic.Edge.Segmented.PART_ATTRIBUTE}]`,
            `[${Schematic.Edge.Segmented.END_ATTRIBUTE}]`,
          ].join(","),
        ).length;
      const e = pipe("e", ["a", "2"], ["b", "1"]);
      await renderSchematic(NODES, [e], ["a", "b", "e"]);
      expect(selectedKeys()).toEqual(["a", "b", "e"]);
      expect(controls()).toBe(0);
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a"]);
      expect(controls()).toBeGreaterThan(0);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
      expect(controls()).toBeGreaterThan(0);
    });

    it("should take no press beside a valve's drawing, in its box, while viewing", async () => {
      await renderSchematic(NODES, [], [], { editable: false });
      const node = query(`.react-flow__node[data-id="a"]`).getBoundingClientRect();
      const drawn = query(
        `.react-flow__node[data-id="a"] .pluto-custom-drawing__frame > svg`,
      ).getBoundingClientRect();
      // The valve on the default pipe draws inside its box, which keeps its old size.
      expect(drawn.left - node.left).toBeGreaterThan(6);
      expect(drawn.top - node.top).toBeGreaterThan(6);
      const hitAt = (x: number, y: number): Element | null | undefined =>
        document.elementFromPoint(x, y)?.closest(".react-flow__node");
      expect(hitAt(node.left + 3, node.top + 3)).toBeNull();
      expect(
        hitAt(drawn.left + drawn.width / 2, drawn.top + drawn.height / 2),
      ).not.toBeNull();
    });

    it("should select a valve on a press on its drawing and click it never", async () => {
      // A shut valve on a local value, which a click would open.
      const shut: NewNode = {
        key: "a",
        position: { x: 100, y: 100 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          orientation: "left",
          states: [{ key: "active", source: { type: "local", value: 0 } }],
        },
      };
      await renderSchematic([shut]);
      const at = `.react-flow__node[data-id="a"]`;
      const drawn = query(
        `${at} .pluto-custom-drawing__frame > svg`,
      ).getBoundingClientRect();
      const fill = (): string =>
        getComputedStyle(query(`${at} .pluto-valve__body`)).fill;
      const before = fill();
      await tap({ x: drawn.left + drawn.width / 2, y: drawn.top + drawn.height / 2 });
      expect(selectedKeys()).toEqual(["a"]);
      await act(async () => await frame());
      expect(fill()).toBe(before);
    });

    it("should clear the selection on a click of empty space in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(selectedKeys()).toEqual([]);
    });

    it("should keep only a selected pipe that lies over a group box", async () => {
      await renderSchematic(GROUPED, [pipe("e", ["a", "2"], ["b", "1"])]);
      // With no box, a first click takes the group, and a second takes its pipe.
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["a", "b", "e", "g"]);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
      await boxSelect("a", "d", ["a", "b", "d", "e", "g"]);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
    });

    it("should clear the selection on a click in the empty middle of a frame", async () => {
      await renderSchematic([FRAME, ...NODES], [pipe("e", ["a", "2"], ["b", "1"])]);
      await boxSelect("a", "b", ["a", "b", "e", "f"]);
      const at = xy.translate(midpoint("e"), { x: 0, y: 60 });
      const box = document
        .elementFromPoint(at.x, at.y)
        ?.closest(".react-flow__nodesselection");
      expect(box).not.toBeNull();
      await tap(at);
      expect(selectedKeys()).toEqual([]);
    });

    it("should fit the view on a Control-click of empty canvas", async () => {
      await renderSchematic(NODES);
      const empty = { x: 700, y: 450 };
      const zoomed = await zoomOut(empty);
      await controlClick(empty);
      await waitFor(() => expect(viewOf()).not.toEqual(zoomed));
    });

    it("should keep the view on a Control-click of a symbol in the box", async () => {
      await renderSchematic(NODES);
      const zoomed = await zoomOut({ x: 700, y: 450 });
      await boxSelect("a", "b");
      await controlClick(body("a"));
      await act(async () => await frame());
      expect(viewOf()).toEqual(zoomed);
    });

    it("should fit the view on a Control-click of empty canvas in the box", async () => {
      await renderSchematic(NODES);
      const zoomed = await zoomOut({ x: 700, y: 450 });
      await boxSelect("a", "b");
      await controlClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      await waitFor(() => expect(viewOf()).not.toEqual(zoomed));
    });

    it("should keep only the clicked item of a selection with no box", async () => {
      await renderSchematic(NODES, [], ["a", "b"]);
      await tap(body("b"));
      expect(selectedKeys()).toEqual(["b"]);
    });

    it("should keep the selection on a right-click of a symbol in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await rightClick(body("a"));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["a", "b"]);
    });

    it("should hover the symbol under the pointer in the box", async () => {
      const s = await renderSchematic(NODES);
      await boxSelect("a", "b");
      const at = body("b");
      fireEvent.mouseMove(document.elementFromPoint(at.x, at.y) ?? document.body, {
        clientX: at.x,
        clientY: at.y,
      });
      expect(s.hovered()).toBe("b");
    });

    it("should keep the selection on a right-click of empty space in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await rightClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["a", "b"]);
    });

    it("should select a line in the box that is not in the selection, on a right-click", async () => {
      // The pipe joins two symbols below the box and loops up between a and b.
      await renderSchematic(
        [...NODES, valve("c", { x: 100, y: 300 }), valve("d", { x: 300, y: 300 })],
        [
          pipe("p", ["c", "2"], ["d", "1"], {
            bends: [
              { x: 220, y: 318 },
              { x: 220, y: 118 },
              { x: 250, y: 118 },
              { x: 250, y: 318 },
            ],
          }),
        ],
      );
      await boxSelect("a", "b");
      await rightClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["p"]);
    });
  });

  describe("box around one symbol", () => {
    it("should draw a pipe from a port of the symbol", async () => {
      const s = await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 500, y: 300 }),
      ]);
      await boxSelect("a");
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]),
      );
    });

    it("should resize the symbol from its corner", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic([
        {
          key: "t",
          position: { x: 100, y: 100 },
          config: { variant: "tank", dimensions },
        },
      ]);
      await boxSelect("t");
      const from = center(
        query(
          `.react-flow__node[data-id="t"] .react-flow__resize-control.bottom.right`,
        ),
      );
      await drag(from, xy.translate(from, { x: 60, y: 60 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).not.toMatchObject({ dimensions });
      });
    });

    it("should move the symbol on an arrow key", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })]);
      await boxSelect("a");
      await press("ArrowRight");
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].position.x).toBeGreaterThan(100);
      });
    });
  });

  describe("lock", () => {
    const NODES: NewNode[] = [
      valve("a", { x: 100, y: 100 }),
      { ...valve("c", { x: 400, y: 300 }), locked: true },
    ];

    it("should take back a lock of the selection in one undo step", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [],
        ["a", "b"],
      );
      const lockOf = async (): Promise<boolean[]> =>
        (await s.stored()).nodes.map((n) => n.locked === true);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Lock/, hidden: true }),
      );
      await waitFor(async () => expect(await lockOf()).toEqual([true, true]));
      s.undo();
      await waitFor(async () => expect(await lockOf()).toEqual([false, false]));
    });

    it("should let a press through a locked symbol, so a box selection starts on it", async () => {
      await renderSchematic(NODES);
      const at = body("c");
      expect(
        document.elementFromPoint(at.x, at.y)?.closest(".react-flow__node"),
      ).toBeNull();
      await boxDrag(at, { x: 60, y: 60 });
      await waitFor(() => expect(selectedKeys()).toEqual(["a"]));
      expect(toFlow(body("c"))).toEqual(toFlow(at));
    });

    it("should select a locked symbol on a right click and offer to unlock it", async () => {
      await renderSchematic(NODES);
      const at = body("c");
      fireEvent.contextMenu(document.elementFromPoint(at.x, at.y) ?? document.body, {
        clientX: at.x,
        clientY: at.y,
      });
      expect(
        await screen.findByRole("menuitem", { name: /^Unlock/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["c"]);
      expect(
        screen.queryByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeNull();
    });

    it("should start and end a line on the ports of a locked symbol", async () => {
      const s = await renderSchematic(NODES);
      const into = port("a", "2");
      const bend = xy.translate(into, { x: 150, y: 0 });
      await drag(into, bend);
      await glide(bend, port("c", "1"), 0);
      await click(port("c", "1"));
      const out = port("c", "2");
      const next = xy.translate(out, { x: 60, y: 0 });
      await drag(out, next);
      await glide(next, port("a", "1"), 0);
      await click(port("a", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>a:1"]),
      );
    });
  });

  describe("junction", () => {
    const NODES = [
      valve("a", { x: 100, y: 100 }),
      valve("b", { x: 500, y: 100 }),
      valve("c", { x: 100, y: 300 }),
      valve("d", { x: 500, y: 300 }),
      junction("j", { x: 300, y: 118 }),
    ];
    const EDGES = [
      pipe("aj", ["a", "2"], ["j", "1"]),
      pipe("jb", ["j", "2"], ["b", "1"]),
      pipe("cd", ["c", "2"], ["d", "1"]),
    ];

    const bores = () =>
      document.querySelectorAll(
        `.${CSS.B("lines")} .${CSS.BE("lines", "core")}[stroke-width]`,
      );

    it.each([
      ["t_junction", 3],
      ["cross_junction", 4],
      ["block_tee", 4],
      ["olet_tee", 3],
    ] as const)(
      "should draw a loose %s with open pipe arms after a drop",
      async (listed, arms) => {
        const s = await renderSchematic([], [], [], {
          listed,
          theme: Theming.SYNNAX_DARK,
        });
        await s.haul(
          [
            Schematic.createHaulItem({
              key: "tee",
              config: { variant: "symbol", spec: { type: "builtin", name: listed } },
            }),
          ],
          center(query(".react-flow")),
        );
        const [tee] = await nodesOf(s, 1);
        await waitFor(() => expect(bores()).toHaveLength(arms));
        expect(port(tee.key, "1").y).toBeCloseTo(body(tee.key).y);
        expect(port(tee.key, "3").x).toBeCloseTo(body(tee.key).x);
        for (const path of bores())
          expect(Number(path.getAttribute("stroke-width"))).toBe(
            Tube.DEFAULT_WIDTH - 2 * Tube.WALL,
          );
        const from = xy.translate(body(tee.key), { x: -12, y: 0 });
        await drag(from, xy.translate(from, { x: 40, y: 0 }));
        await waitFor(async () =>
          expect((await s.stored()).nodes[0].position.x).toBeGreaterThan(
            tee.position.x,
          ),
        );
      },
    );

    it.each([
      ["t_junction", 3, 3],
      ["cross_junction", 4, 1],
      ["block_tee", 4, 4],
      ["olet_tee", 3, 3],
    ] as const)(
      "should update the arms of a placed %s on joining a pipe and undoing it",
      async (listed, loose, joined) => {
        const s = await renderSchematic([], [], [], {
          listed,
          theme: Theming.SYNNAX_LIGHT,
        });
        await s.add();
        const [tee] = await nodesOf(s, 1);
        await waitFor(() => expect(bores()).toHaveLength(loose));
        await s.haul(
          [
            Schematic.createHaulItem({
              key: "a",
              config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
            }),
          ],
          xy.translate(body(tee.key), { x: 180, y: 50 }),
        );
        await nodesOf(s, 2);
        await drag(port("a", "1"), port(tee.key, "2"));
        await waitFor(async () => {
          const { edges } = await s.stored();
          expect(edges).toHaveLength(1);
          expect(edges[0].target.node).toBe(tee.key);
          expect(bores()).toHaveLength(joined);
        });
        s.undo();
        await waitFor(async () => {
          expect((await s.stored()).edges).toHaveLength(0);
          expect(bores()).toHaveLength(loose);
        });
      },
    );

    it.each([1, 2])(
      "should leave a cross with %i lines to its pipes",
      async (count) => {
        await renderSchematic(NODES, EDGES.slice(0, count));
        expect(bores()).toHaveLength(count);
      },
    );

    it.each([
      [2, 4],
      [3, 3],
    ])("should draw a block tee with %i pipes as %i arms", async (count, arms) => {
      await renderSchematic(
        [...NODES.slice(0, 3), junction("j", { x: 300, y: 118 }, "block_tee")],
        [...EDGES.slice(0, 2), pipe("jc", ["j", "3"], ["c", "2"])].slice(0, count),
      );
      expect(bores()).toHaveLength(arms);
    });

    it("should size a junction's box to the junction, so its lines meet at its center", async () => {
      await renderSchematic(NODES, EDGES);
      const { width, height } = query(
        `.react-flow__node[data-id="j"]`,
      ).getBoundingClientRect();
      expect(width).toBeCloseTo(Schematic.Node.JUNCTION_SIZE);
      expect(height).toBeCloseTo(Schematic.Node.JUNCTION_SIZE);
      expect(xy.distance(toFlow(body("j")), { x: 300, y: 118 })).toBeLessThan(0.5);
    });

    const FOLLOWS = CSS.BEM("diagram-edge", "band", "follows");
    const tinted = (): string[] =>
      ["aj", "jb", "cd"].filter((e) =>
        query(
          `.react-flow__edge[data-id="${e}"] .${CSS.BE("diagram-edge", "band")}`,
        ).classList.contains(FOLLOWS),
      );
    const grip = (): Element =>
      query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`);

    it("should tint the lines that follow a tee under the pointer", async () => {
      await renderSchematic(NODES, EDGES);
      act(() => {
        fireEvent.pointerOver(grip());
      });
      expect(tinted()).toEqual(["aj", "jb"]);
      act(() => {
        fireEvent.pointerOut(grip());
      });
      expect(tinted()).toEqual([]);
    });

    it("should drop the tint of a tee that goes away under the pointer", async () => {
      const s = await renderSchematic(NODES, EDGES, ["j"]);
      act(() => {
        fireEvent.pointerOver(grip());
      });
      expect(tinted()).toEqual(["aj", "jb"]);
      fireEvent.contextMenu(query('.react-flow__node[data-id="j"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      await waitFor(async () =>
        expect((await s.stored()).nodes.map((n) => n.key)).not.toContain("j"),
      );
      s.undo();
      await waitFor(() => {
        grip();
        query('.react-flow__edge[data-id="jb"]');
      });
      await act(async () => await frame());
      expect(tinted()).toEqual([]);
    });

    it("should show every tee while a line is drawn", async () => {
      await renderSchematic(NODES, EDGES);
      const SHOWN = CSS.BM("tee", "shown");
      expect(grip().classList).not.toContain(SHOWN);
      const from = port("c", "1");
      await drag(from, xy.translate(from, { x: -60, y: 100 }));
      expect(grip().classList).toContain(SHOWN);
      await press("Escape");
      expect(grip().classList).not.toContain(SHOWN);
    });
  });

  describe("order", () => {
    // zOf returns the level React Flow draws a symbol at.
    const zOf = (node: string): number =>
      Number(
        (query(`.react-flow__node[data-id="${node}"]`) as HTMLElement).style.zIndex,
      );

    const storedZ = async (s: Rendered): Promise<Record<string, number>> =>
      Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n.zIndex]));

    it("should draw a selected symbol under the lines and back over every symbol", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [],
        ["a"],
      );
      await s.order("back");
      await waitFor(async () => expect((await storedZ(s)).a).toBeLessThanOrEqual(-2));
      // A selected symbol draws at its own level, not raised over the rest.
      await waitFor(async () => expect(zOf("a")).toEqual((await storedZ(s)).a));
      await s.order("front");
      await waitFor(async () => {
        const z = await storedZ(s);
        expect(z.a).toBeGreaterThan(z.b);
        expect(zOf("a")).toEqual(z.a);
      });
    });

    it("should step a symbol forward past only the symbol it overlaps", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 110, y: 100 }),
          valve("c", { x: 600, y: 100 }),
        ],
        [],
        ["a"],
      );
      await s.order("forward");
      await waitFor(async () => {
        const z = await storedZ(s);
        expect(z.a).toBeGreaterThan(z.b);
        expect(z.a).toBeLessThan(z.c);
      });
    });
  });

  describe("pipe ends", () => {
    it("should join a regulator straight to a nearby check valve inside their frames", async () => {
      const vertical = (name: string, y: number): NewNode => ({
        key: name,
        position: { x: 74, y },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name },
          orientation: "bottom",
        },
      });
      await renderSchematic(
        [vertical("regulator", 15.1), vertical("check_valve", 70.1)],
        [pipe("short", ["regulator", "2"], ["check_valve", "1"])],
      );
      const points = pointsOf("short");
      expect(points).toHaveLength(2);
      expect(Math.abs(points[0].x - points[1].x)).toBeLessThan(0.5);
      expect(points[0].y).toBeLessThan(points[1].y);
    });

    /** Piece is one subpath of a path that pipes draw over every line, measured on the
     * screen and in the units of the diagram. */
    interface Piece {
      screen: DOMRect;
      box: DOMRect;
    }

    /** passes returns the passes that the lines draw in, in paint order. */
    const passes = (): Element[] => [
      ...document.querySelectorAll(`.${CSS.B("lines")} > g:nth-of-type(2) > g`),
    ];

    /** measure returns each subpath of paths. A pipe joins the shapes of both its ends
     * into one path of each paint, so each subpath is measured on its own. */
    const measure = (paths: SVGPathElement[]): Piece[] =>
      paths.flatMap((path) =>
        (path.getAttribute("d") ?? "")
          .split(/(?=M)/)
          .filter((d) => d !== "")
          .map((d) => {
            const probe = path.cloneNode() as SVGPathElement;
            probe.setAttribute("d", d);
            path.after(probe);
            const piece = {
              screen: probe.getBoundingClientRect(),
              box: probe.getBBox(),
            };
            probe.remove();
            return piece;
          }),
      );

    /** pieces returns each subpath of the paths that pipes draw over every line where
     * they meet symbols: the seams in the ground when ground is true, and the rings in
     * the pipe's color when it is not. */
    const pieces = (ground: boolean): Piece[] => {
      const over = passes().at(-1);
      if (over == null) return [];
      const seam = CSS.BE("lines", "ground");
      const sel = ground ? `path.${seam}` : `path:not(.${seam})`;
      return measure([...over.querySelectorAll<SVGPathElement>(sel)]);
    };

    /** looks returns each look that pipes draw where they meet symbols, as the box on
     * the screen that holds it. A look fills paths in the third pass, beside the
     * stroked walls of the pipes, or in the pass over every line. The subpaths of one
     * look touch, and the looks at the two ends of a pipe stand apart. */
    const looks = (): box.Box[] => {
      const all = passes();
      const paths = [
        ...(all[2]?.querySelectorAll<SVGPathElement>("path:not([stroke-width])") ?? []),
        ...(all.at(-1)?.querySelectorAll<SVGPathElement>("path") ?? []),
      ];
      const touches = (a: box.Box, b: box.Box): boolean =>
        box.left(a) <= box.right(b) &&
        box.left(b) <= box.right(a) &&
        box.top(a) <= box.bottom(b) &&
        box.top(b) <= box.bottom(a);
      let found: box.Box[] = [];
      for (const { screen } of measure(paths)) {
        const piece = box.construct(screen);
        const near = found.filter((f) => touches(f, piece));
        found = [
          ...found.filter((f) => !near.includes(f)),
          box.bound([piece, ...near]),
        ];
      }
      return found;
    };

    /** flanges returns the flanges that pipes draw where they meet symbols, as the seam
     * that each flange holds. */
    const flanges = (): Piece[] => pieces(true);
    const setEnds = async (key: string, value: schematic.Ends): Promise<void> =>
      await act(async () => {
        await client.schematics.dispatch(key, schematic.set({ path: ["ends"], value }));
      });

    it("should draw the schematic's ends where a pipe meets a symbol, and redraw them when they change", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [pipe("ab", ["a", "2"], ["b", "1"])],
      );
      expect(flanges()).toHaveLength(0);
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(2));
      await setEnds(s.key, "plain");
      await waitFor(() => expect(flanges()).toHaveLength(0));
    });

    // A tank draws its own flange, and a pipe draws any other look from where that
    // flange would stand: 2.5 px past the end of the nozzle's fillets.
    const half = { x: 50, y: 50 };
    const ROUND = {
      topLeft: half,
      topRight: half,
      bottomLeft: half,
      bottomRight: half,
    };
    const tank = (
      key: string,
      position: xy.XY,
      config: Partial<schematic.TankNodeConfig> = {},
    ): NewNode => ({ key, position, config: { variant: "tank", ...config } });
    const PLACED: Record<string, schematic.Nozzle> = {
      q: { edge: "right", at: 0.3, blind: false },
    };
    describe.each([
      { name: "the flat side of a tank", round: false, port: "8", up: false },
      { name: "the head of a tank", round: false, port: "2", up: true },
      { name: "the head of a round tank", round: true, port: "2", up: true },
      {
        name: "a nozzle placed off the default points",
        round: false,
        port: "q",
        up: false,
        nozzles: PLACED,
      },
    ])("at $name", ({ round, port, up, nozzles }) => {
      it.each([
        "welded",
        "socket_weld",
        "tri_clamp",
        "grooved",
        "compression",
      ] as const)(
        "should draw %s from where the tank's flange would stand",
        async (ends) => {
          await renderSchematic(
            [
              tank(
                "a",
                { x: 100, y: 300 },
                {
                  ends,
                  ...(round ? { borderRadius: ROUND } : {}),
                  ...(nozzles == null ? {} : { nozzles }),
                },
              ),
              tank("b", up ? { x: 100, y: -100 } : { x: 500, y: 300 }),
            ],
            [pipe("p", ["a", port], ["b", up ? "4" : "7"])],
          );
          await waitFor(() => {
            const fillets = query(
              `.react-flow__node[data-id="a"] .pluto-nozzle__fillets`,
            ).getBoundingClientRect();
            const drawn = looks();
            expect(drawn).toHaveLength(1);
            const [look] = drawn;
            const gap = up
              ? fillets.top - box.bottom(look)
              : box.left(look) - fillets.right;
            expect(gap).toBeCloseTo(2.5, 0);
          });
        },
      );
    });

    it("should draw a nozzle's own look over the tank's", async () => {
      await renderSchematic(
        [
          tank(
            "a",
            { x: 100, y: 100 },
            {
              ends: "flanged",
              nozzles: { q: { edge: "right", at: 0.5, blind: false, ends: "welded" } },
            },
          ),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "q"], ["b", "7"])],
      );
      await waitFor(() => expect(looks()).toHaveLength(1));
    });

    it("should draw no pipe look at a nozzle whose own ends are flanged", async () => {
      await renderSchematic(
        [
          tank(
            "a",
            { x: 100, y: 100 },
            {
              ends: "welded",
              nozzles: { q: { edge: "right", at: 0.5, blind: false, ends: "flanged" } },
            },
          ),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "q"], ["b", "7"])],
      );
      await waitFor(() => {
        expect(
          document.querySelector(`.react-flow__node[data-id="a"] .pluto-nozzle__ring`),
        ).not.toBeNull();
        // The pipe's walls show that it drew, looks and all.
        expect(passes()[2]?.querySelector("path[stroke-width]")).not.toBeNull();
      });
      expect(looks()).toHaveLength(0);
    });

    it("should draw no pipe look at a flanged tank, which draws its own flange", async () => {
      await renderSchematic(
        [
          tank("a", { x: 100, y: 100 }, { ends: "flanged" }),
          tank("b", { x: 500, y: 100 }),
        ],
        [pipe("p", ["a", "8"], ["b", "7"])],
      );
      await waitFor(() =>
        expect(
          document.querySelector(`.react-flow__node[data-id="a"] .pluto-nozzle__ring`),
        ).not.toBeNull(),
      );
      expect(flanges()).toHaveLength(0);
    });

    it("should take a symbol's own ends over the schematic's", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              orientation: "left",
              ends: "plain",
            },
          },
          valve("b", { x: 400, y: 100 }),
        ],
        [pipe("ab", ["a", "2"], ["b", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(1));
    });

    it.each([
      ["heat_exchanger_plate", "1", 1],
      ["cryopump", "1", 1],
      ["cryopump", "2", 2],
      ["cold_trap", "2", 1],
      ["cold_trap", "3", 2],
    ] as const)(
      "should respect built-in flanges at %s port %s",
      async (name, handle, count) => {
        const symbol = (key: string, position: xy.XY): NewNode => ({
          key,
          position,
          config: {
            variant: "symbol",
            spec: { type: "builtin", name },
          },
        });
        const s = await renderSchematic(
          [valve("a", { x: 100, y: 100 }), symbol("b", { x: 400, y: 140 })],
          [pipe("ab", ["a", "2"], ["b", handle])],
        );
        await setEnds(s.key, "flanged");
        // Wait for the valve's ring before counting. Measuring flanges changes the
        // DOM and would trigger a retry on every failed count.
        await waitFor(() => expect(flanges().length).toBeGreaterThan(0));
        expect(flanges()).toHaveLength(count);
      },
    );

    /** flangeAt returns the count of rings and the width of the seam of the flange
     * that a pipe draws at a port, and where its seam and its first ring start on the
     * screen. */
    const flangeAt = (
      node: string,
      param: string,
    ): { rings: number; seam: number; from: number; ring: number } => {
      const at = port(node, param);
      const center = ({ screen: r }: Piece): xy.XY => ({
        x: r.left + r.width / 2,
        y: r.top + r.height / 2,
      });
      const seam = flanges().reduce((a, b) =>
        xy.distance(center(a), at) <= xy.distance(center(b), at) ? a : b,
      );
      // The rings of the flange stand against its seam, well short of the other end of
      // the pipe.
      const rings = pieces(false).filter(
        (r) => xy.distance(center(r), center(seam)) < 3 * seam.screen.width + 2,
      );
      return {
        rings: rings.length,
        seam: seam.box.width,
        from: seam.screen.left,
        ring: Math.min(...rings.map(({ screen }) => screen.left)),
      };
    };

    /** faceOf returns where the outline of a symbol's drawing ends on its right, on the
     * screen. */
    const faceOf = (node: string): number => {
      const shapes = [
        ...query(
          `.react-flow__node[data-id="${node}"] svg`,
        ).querySelectorAll<SVGGraphicsElement>("path, circle"),
      ];
      return Math.max(
        ...shapes.map((el) => {
          const style = getComputedStyle(el);
          const width = style.stroke === "none" ? 0 : parseFloat(style.strokeWidth);
          return el.getBoundingClientRect().right + (width * el.getScreenCTM()!.a) / 2;
        }),
      );
    };

    it("should draw only the pipe's ring at a valve, whose flat ends are flange faces, and a whole flange at a pump", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "ball_valve" },
              orientation: "left",
            },
          },
          {
            key: "p",
            position: { x: 400, y: 80 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "pump" },
              orientation: "left",
            },
          },
        ],
        [pipe("ap", ["a", "2"], ["p", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => expect(flanges()).toHaveLength(2));
      const valve = flangeAt("a", "2");
      expect(valve).toMatchObject({ rings: 1, seam: 2.5 });
      // The seam starts at the valve's flat end, and the ring stands a seam's width
      // from it, each within half a pixel.
      const face = faceOf("a");
      expect(valve.from).toBeLessThan(face + 0.5);
      expect(valve.ring - face).toBeCloseTo(2.5, 0);
      expect(flangeAt("p", "1")).toMatchObject({ rings: 2, seam: 2.5 });
    });

    it("should leave the ends at an agitator to the agitator, which draws its flange", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 300 }), agitator("g", { x: 400, y: 200 })],
        [pipe("ga", ["g", "4"], ["a", "1"])],
      );
      await setEnds(s.key, "flanged");
      // Only the valve's end draws a flange: the pipe's ring against its face.
      await waitFor(() => expect(flanges()).toHaveLength(1));
      expect(flangeAt("a", "1")).toMatchObject({ rings: 1 });
    });

    describe("at a tank's nozzle", () => {
      /** RED is the pipe's color, which no gray of the theme takes, so a sample tells
       * the pipe from the tank and the ground. */
      const RED = { type: "fixed" as const, value: [255, 0, 0, 1] as color.RGBA };
      const ZOOM = 3;

      // A pixel on a thin curve can blend the wall and its background at unit zoom.
      const wallColor = (): number[] => {
        const ring = query(`.react-flow__node[data-id="a"] .${CSS.BE("tank", "ring")}`);
        return srgb(getComputedStyle(ring).fill).slice(0, 3);
      };

      /** Wall is where one pipe wall of a nozzle leaves its fillet, on the screen, and
       * the direction out of the tank along it. */
      interface Wall {
        from: xy.XY;
        out: xy.XY;
      }

      /** wallsOf returns where each pipe wall of tank a's one opening leaves its
       * fillet. Each fillet runs from that point into the tank, so it gives the way
       * out. */
      const wallsOf = (): Wall[] => {
        const curves = query(
          `.react-flow__node[data-id="a"] .${CSS.BE("nozzle", "fillets")}`,
        ) as SVGPathElement;
        const ctm = curves.getScreenCTM();
        if (ctm == null) throw new Error("no screen transform");
        const points = [
          ...(curves.getAttribute("d") ?? "").matchAll(/(-?[\d.]+),(-?[\d.]+)/g),
        ].map(([, x, y]) => new DOMPoint(Number(x), Number(y)).matrixTransform(ctm));
        const [a, ca, , b, cb] = points;
        return [
          [a, ca],
          [b, cb],
        ].map(([from, control]) => ({
          from: { x: from.x, y: from.y },
          out: xy.normalize({ x: from.x - control.x, y: from.y - control.y }),
        }));
      };

      /** faceAt returns how far out along a wall a shape starts: the flange of a
       * flanged nozzle, given as its element, or a pipe's look, given as its box on the
       * screen. */
      const faceAt = ({ from, out }: Wall, shape: Element | box.Box): number => {
        const b =
          shape instanceof Element
            ? box.construct(shape.getBoundingClientRect())
            : shape;
        const near = {
          x: out.x > 0 ? box.left(b) : out.x < 0 ? box.right(b) : from.x,
          y: out.y > 0 ? box.top(b) : out.y < 0 ? box.bottom(b) : from.y,
        };
        return xy.dot(xy.sub(near, from), out);
      };

      /** zoomIn zooms the view in about the nozzle, as a pinch does, until one unit of
       * the schematic spans at least ZOOM pixels. It returns the zoom it reached. */
      const zoomIn = async (): Promise<number> => {
        const at = port("a", "q");
        const scale = (): number => new DOMMatrix(viewOf()).a;
        for (let i = 0; i < 20 && scale() < ZOOM; i++) {
          const before = viewOf();
          await act(async () => {
            (document.elementFromPoint(at.x, at.y) ?? document.body).dispatchEvent(
              new WheelEvent("wheel", {
                bubbles: true,
                cancelable: true,
                clientX: at.x,
                clientY: at.y,
                deltaY: -100,
                ctrlKey: true,
              }),
            );
          });
          await waitFor(() => expect(viewOf()).not.toEqual(before));
        }
        // Lines lay out a frame after the view moves.
        await act(async () => {
          await frame();
          await frame();
        });
        return scale();
      };

      /** chroma returns how far a color sits from a gray. */
      const chroma = (c: number[]): number => Math.max(...c) - Math.min(...c);

      const SIDE = { edge: "right", at: 0.5, blind: false } as const;
      // A sphere's wall slopes steeply here, so one fillet ends well out of the other.
      const SLOPE = { edge: "left", at: 0.2, blind: false } as const;

      it.each([
        { name: "a flanged nozzle on a flat side", nozzle: SIDE, sphere: false },
        { name: "a flanged nozzle where a sphere slopes", nozzle: SLOPE, sphere: true },
      ])(
        "should draw the neck of $name in the tank's color, with no pipe between the flange and the wall",
        async ({ nozzle, sphere }) => {
          await renderSchematic(
            [
              tank(
                "a",
                { x: 150, y: 20 },
                {
                  ends: "flanged",
                  ...(sphere
                    ? { shape: "sphere", dimensions: { width: 120, height: 120 } }
                    : {}),
                  nozzles: { q: nozzle },
                },
              ),
              valve("b", { x: sphere ? 0 : 400, y: 0 }),
            ],
            [pipe("p", ["a", "q"], ["b", sphere ? "2" : "1"], { strokeColor: RED })],
            [],
            { theme: Theming.SYNNAX_LIGHT },
          );
          const color = wallColor();
          const zoom = await zoomIn();
          const ring = await waitFor(() =>
            query(`.react-flow__node[data-id="a"] .${CSS.BE("nozzle", "ring")}`),
          );
          const walls = wallsOf();
          // Each wall runs from its fillet to the flange in the tank's color.
          for (const [i, wall] of walls.entries()) {
            const face = faceAt(wall, ring);
            const steps = Math.floor(face / 0.5);
            const on = Array.from({ length: steps }, (_, k) =>
              xy.translate(wall.from, xy.scale(wall.out, k * 0.5)),
            );
            (await pixels(on)).forEach((c, k) =>
              expect(
                Math.hypot(...c.map((v, j) => v - color[j])),
                `wall ${i} at ${k}: ${c.join(",")}`,
              ).toBeLessThan(48),
            );
          }
          // No pipe shows between the flange and the inside of the wall, across the
          // whole pipe.
          const [a, b] = walls;
          const { out } = a;
          const across = xy.normalize(xy.sub(b.from, a.from));
          const middle = xy.scale(xy.translate(a.from, b.from), 0.5);
          const handle = port("a", "q");
          const back = xy.dot(xy.sub(handle, middle), out) - 2 * zoom;
          const face = Math.min(...walls.map((w) => faceAt(w, ring)));
          const half = xy.distance(a.from, b.from) / 2 + 2 * zoom;
          const grid: xy.XY[] = [];
          for (let v = back; v < face - 0.5; v += 1)
            for (let s = -half; s <= half; s += 1)
              grid.push(xy.translate(middle, xy.scale(out, v), xy.scale(across, s)));
          (await pixels(grid)).forEach((c, k) =>
            expect(chroma(c), `${c.join(",")} at ${k}`).toBeLessThan(32),
          );
        },
      );

      it("should draw the neck of a welded nozzle in the tank's color up to the pipe's weld", async () => {
        await renderSchematic(
          [
            tank("a", { x: 150, y: 20 }, { ends: "welded", nozzles: { q: SIDE } }),
            valve("b", { x: 400, y: 0 }),
          ],
          [pipe("p", ["a", "q"], ["b", "1"], { strokeColor: RED })],
          [],
          { theme: Theming.SYNNAX_LIGHT },
        );
        const color = wallColor();
        const zoom = await zoomIn();
        const at = port("a", "q");
        const weld = await waitFor(() => {
          const found = looks();
          expect(found).not.toHaveLength(0);
          return found.reduce((a, b) =>
            xy.distance(box.center(a), at) <= xy.distance(box.center(b), at) ? a : b,
          );
        });
        const walls = wallsOf();
        for (const [i, wall] of walls.entries()) {
          const face = faceAt(wall, weld);
          // The weld starts 2.5 px past the fillets, where the neck ends.
          expect(face / zoom).toBeCloseTo(2.5, 0);
          const on = Array.from({ length: Math.floor(face / 0.5) }, (_, k) =>
            xy.translate(wall.from, xy.scale(wall.out, k * 0.5)),
          );
          (await pixels(on)).forEach((c, k) =>
            expect(
              Math.hypot(...c.map((v, j) => v - color[j])),
              `wall ${i} at ${k}: ${c.join(",")}`,
            ).toBeLessThan(48),
          );
        }
      });
    });

    it("should leave the ends at a junction to the junction, and at a tank to the tank", async () => {
      const s = await renderSchematic(
        [
          { key: "t", position: xy.ZERO, config: { variant: "tank" } },
          valve("a", { x: 400, y: 0 }),
          junction("j", { x: 300, y: 300 }),
          valve("b", { x: 500, y: 282 }),
        ],
        [pipe("ta", ["t", "8"], ["a", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      await setEnds(s.key, "flanged");
      await waitFor(() => {
        expect(flanges()).toHaveLength(2);
        // The tank joins the rings of its flanges into one path.
        const rings = [...document.querySelectorAll(`.${CSS.BE("nozzle", "ring")}`)];
        expect(
          rings.flatMap((r) => r.getAttribute("d")?.match(/M/g) ?? []),
        ).toHaveLength(2);
      });
    });
  });

  describe("change symbol", () => {
    const symbol = (
      builtin: string,
      name: string,
      label: Partial<schematic.LabelConfig> = {},
    ): NewNode => ({
      key: "a",
      name,
      position: { x: 100, y: 100 },
      config: { variant: "symbol", spec: { type: "builtin", name: builtin }, label },
    });
    interface Drawn {
      name: string;
      label?: schematic.LabelConfig;
      side?: location.Location;
    }

    const drawn = async (s: Rendered): Promise<Drawn> => {
      const node = (await s.stored()).nodes.find((n) => n.key === "a");
      if (node == null) throw new Error("the schematic lost its symbol");
      return {
        name: node.name,
        ...(Schematic.Node.isLabeled(node.config) && {
          label: node.config.label,
          side: Schematic.Node.labelSide(node.config),
        }),
      };
    };

    it.each([
      [
        "move a label inside a bubble above a valve",
        symbol("instrument_bubble", "OX-PT-01"),
        "gate_valve",
        { name: "OX-PT-01", side: "top" },
      ],
      [
        "name a transmitter that has its default name after the bubble, with its label inside",
        symbol("pressure_transmitter", "Pressure transmitter"),
        "instrument_bubble",
        { name: "PT 101", side: "center", label: { text: "" } },
      ],
      [
        "keep the own text of a label where it is",
        symbol("pressure_transmitter", "Pressure transmitter", { text: "Chamber" }),
        "instrument_bubble",
        { name: "PT 101", side: "top", label: { text: "Chamber" } },
      ],
      [
        "move a label inside a tank above a valve",
        {
          key: "a",
          name: "TK-1",
          position: { x: 100, y: 100 },
          config: {
            variant: "tank",
            places: { items: [{ item: "label", side: "center" }] },
          },
        } satisfies NewNode,
        "gate_valve",
        { name: "TK-1", side: "top" },
      ],
    ] as const)("should %s", async (_, node, name, expected) => {
      const s = await renderSchematic([node], [], ["a"]);
      await s.change(name);
      await waitFor(async () => expect(await drawn(s)).toMatchObject(expected));
    });

    it("should keep the config of a symbol that stays the same", async () => {
      const node = symbol("vent", "Vent");
      const scaled = { ...node, config: { ...node.config, scale: 1.5 } } as NewNode;
      const s = await renderSchematic([scaled], [], ["a"]);
      const before = await s.stored();
      await s.change("vent");
      await s.change("flange");
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ scale: 1 }),
      );
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toEqual(before.nodes));
    });

    it("should take the symbol and its name back in one undo", async () => {
      const s = await renderSchematic([symbol("gate_valve", "Gate valve")], [], ["a"]);
      await s.change("solenoid_valve");
      await waitFor(async () =>
        expect(await drawn(s)).toMatchObject({ name: "Solenoid" }),
      );
      s.undo();
      await waitFor(async () => {
        const [node] = (await s.stored()).nodes;
        expect(node).toMatchObject({
          name: "Gate valve",
          config: { spec: { name: "gate_valve" } },
        });
      });
    });
  });

  describe("places", () => {
    it("should move a name to another side, and back in one undo", async () => {
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          { ...valve("b", { x: 400, y: 100 }), name: "Outlet" },
        ],
        [],
        ["a"],
      );
      const placesOf = async (key: string): Promise<schematic.Places | undefined> => {
        const config = (await s.stored()).nodes.find((n) => n.key === key)?.config;
        if (config == null || !Schematic.Node.isLabeled(config)) return undefined;
        return config.places;
      };
      const label = await waitFor(() =>
        query('.react-flow__node[data-id="a"] [data-grid-item="label"]'),
      );
      const { x, y } = box.center(box.construct(label));
      // Synthetic events have no pointer for the browser to capture.
      label.setPointerCapture = vi.fn();
      const at = { pointerId: 1, clientX: x, clientY: y + 120 };
      fireEvent.pointerDown(label, {
        ...at,
        clientY: y,
        button: 0,
        isPrimary: true,
      });
      fireEvent.pointerMove(label, at);
      await act(frame);
      fireEvent.pointerUp(label, at);
      await waitFor(async () =>
        expect((await placesOf("a"))?.items).toMatchObject([
          { item: "label", side: "bottom" },
        ]),
      );
      expect((await placesOf("b"))?.items).toEqual([]);
      s.undo();
      await waitFor(async () =>
        expect(await placesOf("a")).toEqual({ items: [], sides: [] }),
      );
    });
  });

  describe("control icon", () => {
    const createChannel = async (): Promise<channel.Key> => {
      const { key } = await client.channels.create({
        name: `control_icon_${uuid.create()}`,
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      return key;
    };
    const boxIn = (node: string, selector: string): box.Box =>
      box.construct(query(`.react-flow__node[data-id="${node}"] ${selector}`));

    // The boxes of the symbols, then the lines, then the icons follow a change.
    const settle = async (): Promise<void> =>
      await act(async () => {
        for (let i = 0; i < 8; i++) await frame();
      });

    // The canvas of a spec draws no number, so this gives the box of a readout the
    // width that a longer number asks for.
    const widen = async (node: string, width: number): Promise<void> => {
      const el = query(
        `.react-flow__node[data-id="${node}"] .pluto-readout__reading`,
      ) as HTMLElement;
      el.style.minWidth = `${width}px`;
      await settle();
    };

    const pump = (
      key: string,
      position: xy.XY,
      command: channel.Key,
      config: Partial<schematic.SymbolNodeConfig> = {},
    ): NewNode => ({
      key,
      position,
      config: {
        variant: "symbol",
        spec: { type: "builtin", name: "pump" },
        states: [{ key: "active", source: { type: "channel", command } }],
        ...config,
      },
    });
    const FLOATING = ".pluto-symbol-control-icon--floating";

    describe("while a live value changes", () => {
      it("should place again only the icon of the symbol whose readout grew", async () => {
        const [rate, a, b] = [
          await createChannel(),
          await createChannel(),
          await createChannel(),
        ];
        const control = createControl();
        await renderSchematic(
          [
            {
              name: "Main pump",
              ...pump("a", { x: 300, y: 200 }, a, {
                states: [
                  { key: "rate", source: { type: "channel", key: rate } },
                  { key: "active", source: { type: "channel", command: a } },
                ],
                places: {
                  items: [
                    { item: "label", side: "bottom", nudge: xy.ZERO },
                    { item: "readout", side: "bottom", nudge: xy.ZERO },
                  ],
                  sides: [{ side: "bottom", direction: "x", align: "center" }],
                },
              }),
            },
            pump("b", { x: 400, y: 213 }, b),
          ],
          [],
          [],
          { control },
        );
        await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
        await expect
          .poll(() => box.left(boxIn("a", FLOATING)))
          .toBeGreaterThan(box.right(boxIn("a", ".pluto-symbol__readout")));
        await settle();
        const still = boxIn("b", FLOATING);
        const before = boxIn("a", FLOATING);
        const label = boxIn("a", ".pluto-symbol__label");
        await widen("a", 240);
        expect(boxIn("a", ".pluto-symbol__label")).not.toEqual(label);
        const readout = boxIn("a", ".pluto-symbol__readout");
        expect(box.right(readout)).toBeGreaterThan(box.right(still));
        expect(boxIn("b", FLOATING)).toEqual(still);
        const after = boxIn("a", FLOATING);
        expect(after).not.toEqual(before);
        expect(box.areaIsZero(box.intersection(after, readout))).toBe(true);
        expect(box.areaIsZero(box.intersection(after, still))).toBe(true);
      });

      // The readout symbol r is beside the icon of a.
      const setupBeside = async (): Promise<{
        key: string;
        readout: () => box.Box;
      }> => {
        const [rate, command] = [await createChannel(), await createChannel()];
        const control = createControl();
        const { key } = await renderSchematic(
          [
            pump("a", { x: 400, y: 355 }, command),
            {
              key: "r",
              position: { x: 340, y: 405 },
              config: { variant: "readout", channel: rate },
            },
          ],
          [],
          [],
          { control },
        );
        await control.hold({ channel: command, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        const readout = (): box.Box =>
          box.construct(query('.react-flow__node[data-id="r"]'));
        return { key, readout };
      };

      it("should hold an icon still when a readout symbol beside it grows", async () => {
        const { readout } = await setupBeside();
        const still = boxIn("a", FLOATING);
        await widen("r", 110);
        expect(box.areaIsZero(box.intersection(readout(), still))).toBe(false);
        expect(boxIn("a", FLOATING)).toEqual(still);
      });

      it("should hold an icon still when a readout grows after a selection", async () => {
        const { readout } = await setupBeside();
        const still = boxIn("a", FLOATING);
        await tap(center(query('.react-flow__node[data-id="a"]')));
        await waitFor(() =>
          expect(query('.react-flow__node.selected[data-id="a"]')).toBeTruthy(),
        );
        await settle();
        await widen("r", 110);
        expect(box.areaIsZero(box.intersection(readout(), still))).toBe(false);
        expect(boxIn("a", FLOATING)).toEqual(still);
      });

      it("should move an icon out of the way of a symbol that a person widens", async () => {
        const { key, readout } = await setupBeside();
        const before = boxIn("a", FLOATING);
        await act(async () => {
          await client.schematics.dispatch(
            key,
            schematic.set({ path: ["nodes", "r", "config", "inlineSize"], value: 110 }),
          );
        });
        await waitFor(() =>
          expect(box.areaIsZero(box.intersection(readout(), before))).toBe(false),
        );
        await settle();
        expect(box.areaIsZero(box.intersection(readout(), boxIn("a", FLOATING)))).toBe(
          true,
        );
      });
    });

    describe("beside a readout that takes its size late", () => {
      interface Late {
        /** node is a symbol at (300, 200) whose readout takes its size on release. */
        node: NewNode;
        options: RenderOptions;
        release: () => void;
      }

      const lateNames = async (
        node: (state: channel.Key, enumeration: string) => NewNode["config"],
      ): Promise<Late> => {
        const { key } = await client.enumerations.create({
          name: uuid.create(),
          entries: [
            {
              key: uuid.create(),
              name: "Closed and locked by the interlock",
              value: 0,
            },
            { key: uuid.create(), name: "Open", value: 1 },
          ],
        });
        const { middleware, engage, release } = createRequestHold((target) =>
          target.endsWith("/enumeration/retrieve"),
        );
        engage();
        return {
          node: {
            key: "r",
            position: { x: 300, y: 200 },
            config: node(await createChannel(), key),
          },
          options: { viewer: createTestClient({ middleware: [middleware] }) },
          release,
        };
      };

      // The canvas of a spec draws nothing, so release draws each number once.
      const lateNumber = async (
        node: (rate: channel.Key) => NewNode["config"],
      ): Promise<Late> => {
        const draws = new Map<string, () => void>();
        class LateValue extends value.Value {
          override afterUpdate(ctx: aether.Context): void {
            super.afterUpdate(ctx);
            draws.set(this.key, () =>
              this.afterDraw(
                this.layout({
                  region: box.ZERO,
                  canvases: ["upper2d"],
                  pointer: null,
                  viewportScale: xScale.XY.IDENTITY,
                }),
              ),
            );
          }
        }
        return {
          node: {
            key: "r",
            position: { x: 300, y: 200 },
            config: node(await createChannel()),
          },
          options: { registry: { [value.Value.TYPE]: LateValue } },
          release: () => draws.forEach((draw) => draw()),
        };
      };

      it.each<[string, () => Promise<Late>, string, xy.XY]>([
        [
          "the names of a state",
          async () =>
            await lateNames((state, enumeration) => ({
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              states: [
                { key: "active", enumeration, source: { type: "channel", key: state } },
              ],
            })),
          ".pluto-symbol__readout",
          { x: 420, y: 213 },
        ],
        [
          "the names of a readout symbol",
          async () =>
            await lateNames((channel, enumeration) => ({
              variant: "readout",
              channel,
              enumeration,
            })),
          ".pluto-readout",
          { x: 420, y: 150 },
        ],
        [
          "the default width of a number",
          async () =>
            await lateNumber((rate) => ({
              variant: "symbol",
              spec: { type: "builtin", name: "pump" },
              states: [
                {
                  key: "rate",
                  source: { type: "channel", key: rate },
                  precision: 10,
                },
              ],
            })),
          ".pluto-symbol__readout",
          { x: 365, y: 213 },
        ],
        [
          "the default width of a readout symbol",
          async () =>
            await lateNumber((channel) => ({
              variant: "readout",
              channel,
              precision: 10,
            })),
          ".pluto-readout",
          { x: 380, y: 150 },
        ],
      ])("should move an icon out of the way of %s", async (_, late, readout, at) => {
        const { node, options, release } = await late();
        const command = await createChannel();
        const control = createControl();
        await renderSchematic([node, pump("b", at, command)], [], [], {
          ...options,
          control,
        });
        await control.hold({ channel: command, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        const before = boxIn("b", FLOATING);
        const small = boxIn("r", readout);
        await act(async () => release());
        await waitFor(() =>
          expect(box.width(boxIn("r", readout))).toBeGreaterThan(box.width(small)),
        );
        await settle();
        const wide = boxIn("r", readout);
        expect(box.areaIsZero(box.intersection(wide, before))).toBe(false);
        expect(box.areaIsZero(box.intersection(wide, boxIn("b", FLOATING)))).toBe(true);
      });
    });

    describe("beside an icon that a person placed", () => {
      // The clear spot beside the readout of a is also the spot below b.
      const setup = async (
        order: ["a", "b"] | ["b", "a"],
        side: location.Outer,
      ): Promise<{ control: TestControl; a: channel.Key }> => {
        const [rate, a, b] = [
          await createChannel(),
          await createChannel(),
          await createChannel(),
        ];
        const control = createControl();
        const nodes = {
          a: pump("a", { x: 300, y: 200 }, a, {
            states: [
              { key: "rate", source: { type: "channel", key: rate } },
              { key: "active", source: { type: "channel", command: a } },
            ],
          }),
          b: pump("b", { x: 368, y: 214 }, b, {
            places: { items: [{ item: "control", side, nudge: xy.ZERO }], sides: [] },
          }),
        };
        await renderSchematic(
          order.map((key) => nodes[key]),
          [],
          [],
          { control },
        );
        await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        return { control, a };
      };

      it("should take the spot that the placed icon left free", async () => {
        await setup(["b", "a"], "top");
        expect(box.left(boxIn("a", FLOATING))).toBeGreaterThan(
          box.right(boxIn("a", ".pluto-symbol__readout")),
        );
      });

      it("should keep clear of the placed icon", async () => {
        const { control, a } = await setup(["a", "b"], "bottom");
        const placed = boxIn("b", ".pluto-control-icon");
        const icon = boxIn("a", FLOATING);
        expect(box.areaIsZero(box.intersection(icon, placed))).toBe(true);
        // The place of an icon stays when nobody has control of its symbol.
        await control.hold({ channel: a, key: "purge" });
        await waitFor(() =>
          expect(
            document.querySelector('[data-id="b"] .pluto-control-icon'),
          ).toBeNull(),
        );
        await settle();
        expect(boxIn("a", FLOATING)).toEqual(icon);
      });
    });

    it("should keep clear of a placed icon that a person shows again", async () => {
      const [a, b] = [await createChannel(), await createChannel()];
      const control = createControl();
      // The icon of a setpoint draws over the clear spot below a.
      const { key } = await renderSchematic(
        [
          pump("a", { x: 300, y: 200 }, a),
          {
            key: "b",
            position: { x: 240, y: 297 },
            config: {
              variant: "setpoint",
              commandChannel: b,
              label: { hidden: true },
              control: { hidden: true },
              places: {
                items: [{ item: "control", side: "top", nudge: xy.ZERO }],
                sides: [],
              },
            },
          },
        ],
        [],
        [],
        { control },
      );
      await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
      await waitFor(() => expect(query(FLOATING)).toBeTruthy());
      await settle();
      const before = boxIn("a", FLOATING);
      await act(async () => {
        await client.schematics.dispatch(
          key,
          schematic.set({
            path: ["nodes", "b", "config", "control"],
            value: { hidden: false },
          }),
        );
      });
      const shown = await waitFor(() => boxIn("b", ".pluto-control-icon"));
      await settle();
      expect(box.areaIsZero(box.intersection(shown, before))).toBe(false);
      expect(box.areaIsZero(box.intersection(shown, boxIn("a", FLOATING)))).toBe(true);
    });

    it("should hold still when the hidden icon of another symbol shows", async () => {
      const [a, b] = [await createChannel(), await createChannel()];
      const control = createControl();
      // The hidden icon draws over the clear spot below a.
      await renderSchematic(
        [
          pump("a", { x: 300, y: 200 }, a),
          {
            key: "b",
            position: { x: 240, y: 297 },
            config: {
              variant: "setpoint",
              commandChannel: b,
              label: { hidden: true },
              control: { hidden: true },
              places: {
                items: [{ item: "control", side: "top", nudge: xy.ZERO }],
                sides: [],
              },
            },
          },
        ],
        [],
        [],
        { control, editable: false },
      );
      await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
      await waitFor(() => expect(query(FLOATING)).toBeTruthy());
      await settle();
      const before = boxIn("a", FLOATING);
      const input = query('.react-flow__node[data-id="b"] input');
      await act(async () => {
        fireEvent.change(input, { target: { value: "42" } });
        fireEvent.blur(input);
      });
      await act(async () => void fireEvent.click(screen.getByText("Set")));
      const shown = await waitFor(() => boxIn("b", ".pluto-control-icon"));
      await settle();
      expect(box.areaIsZero(box.intersection(shown, before))).toBe(false);
      expect(boxIn("a", FLOATING)).toEqual(before);
    });

    it("should keep clear of a symbol that comes to its spot", async () => {
      const command = await client.channels.create({
        name: `command_${uuid.create()}`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      const control = createControl();
      await renderSchematic(
        [
          {
            key: "a",
            position: { x: 300, y: 200 },
            config: { variant: "setpoint", commandChannel: command.key },
          },
          { key: "b", position: { x: 600, y: 400 }, config: { variant: "setpoint" } },
        ],
        [],
        [],
        { control },
      );
      await control.hold({ channel: command.key, key: "purge" });
      const boxOf = (selector: string): box.Box => box.construct(query(selector));
      const icon = (): box.Box => boxOf(".pluto-symbol-control-icon--floating");
      const a = boxOf('.react-flow__node[data-id="a"]');
      const under = await waitFor(icon);
      expect(box.top(under)).toBeGreaterThan(box.bottom(a));
      await drag(body("b"), box.center(under));
      await waitFor(() => {
        expect(xy.equals(box.topLeft(icon()), box.topLeft(under))).toBe(false);
        const b = boxOf('.react-flow__node[data-id="b"]');
        expect(box.area(box.intersection(icon(), b))).toBe(0);
        expect(box.area(box.intersection(icon(), a))).toBe(0);
      });
    });
  });

  describe("layers", () => {
    it("should draw the lines on their own layer in WebKit alone", async () => {
      await renderSchematic([valve("a", { x: 100, y: 100 })]);
      const webkit = window.CSS.supports("font: -apple-system-body");
      expect(getComputedStyle(query(`.${CSS.B("lines")}`)).willChange).toBe(
        webkit ? "transform" : "auto",
      );
    });

    /** fan is a red symbol with a part that turns, or none that moves. */
    const fan = async (turning: boolean): Promise<schematic.symbol.Ref> => {
      const { key } = await client.schematics.symbols.create({
        name: `fan_${uuid.create()}`,
        data: {
          drawing: {
            type: "svg",
            markup:
              '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect width="100" height="100" fill="#ff0000"/><rect class="fan" x="45" y="80" width="10" height="10"/></svg>',
          },
          parts: [{ key: "fan", name: "Fan", selectors: [".fan"] }],
          handles: [{ key: "1", position: { x: 0, y: 0.5 }, orientation: "left" }],
          states: [],
          commands: [],
          looks: turning
            ? [{ key: "spin", part: "fan", motion: { type: "spin", rate: 1 } }]
            : [],
          interactions: [],
          scale: 1,
          strokeScaled: false,
          previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
        },
      });
      return { type: "custom", key };
    };

    // A pump draws in a frame, so its drawing is positioned.
    const pump = async (): Promise<schematic.symbol.Ref> => ({
      type: "builtin",
      name: "pump",
    });

    it.each<[string, () => Promise<schematic.symbol.Ref>, boolean]>([
      ["a drawing that stands still", async () => await fan(false), false],
      ["a drawing that moves", async () => await fan(true), false],
      ["a drawing that moves, in edit mode", async () => await fan(true), true],
      ["a drawing in a frame", pump, false],
      ["a drawing in a frame, in edit mode", pump, true],
    ])("should show a label on %s", async (_, createSpec, editable) => {
      const node: NewNode = {
        key: "f",
        name: "\u2588\u2588\u2588",
        position: { x: 100, y: 100 },
        config: {
          variant: "symbol",
          spec: await createSpec(),
          color: { type: "fixed", value: color.construct("#ff0000") },
          places: {
            items: [{ item: "label", side: "top", nudge: { x: 0, y: 50 } }],
            sides: [],
          },
        },
      };
      await renderSchematic([node], [], [], { editable });
      const label = query(`.${CSS.BE("symbol", "label")}`);
      const [shown] = await pixels([center(label)]);
      expect(shown).toEqual(srgb(getComputedStyle(label).color).slice(0, 3));
    });
  });

  describe("size on screen", () => {
    const NODES = [
      valve("a", { x: 100, y: 100 }),
      junction("j", { x: 300, y: 118 }),
      valve("b", { x: 500, y: 100 }),
      { key: "l", position: { x: 100, y: 300 }, config: { variant: "line" as const } },
    ];
    const EDGES = [
      pipe("aj", ["a", "2"], ["j", "1"]),
      pipe("jb", ["j", "2"], ["b", "1"]),
    ];

    /** dotOf returns the scale on screen of a port of the node. */
    const dotOf = (node: string): number => {
      const handle = query(`.react-flow__handle[data-nodeid="${node}"]`);
      const { scale } = getComputedStyle(handle, "::after");
      return Number(scale) * new DOMMatrix(viewOf()).a;
    };

    it.each([
      ["tee", [], `.react-flow__node[data-id="j"] .${CSS.B("tee")}`],
      ["selected pipe's end", ["aj"], `.${CSS.BE("diagram-edge", "end")}`],
      ["selected line's end", ["l"], `.${CSS.BE("line", "end")}`],
    ])("should hold for a %s on each step of a zoom", async (_, selected, part) => {
      await renderSchematic(NODES, EDGES, selected);
      const width = (): number => query(part).getBoundingClientRect().width;
      const before = width();
      await zoomOut({ x: 700, y: 450 }, 20);
      expect(width()).toBeCloseTo(before);
      await zoomOut({ x: 700, y: 450 }, 20);
      expect(width()).toBeCloseTo(before);
    });

    it.each([
      ["pipe", 18, '.react-flow__edge[data-id="jb"] .react-flow__edge-interaction'],
      ["drawn line", 16, `.${CSS.BE("line", "hit")}`],
      ["box", 8, `.${CSS.B("box-frame")} rect`],
    ])(
      "should hold for the press band of a %s after a zoom",
      async (_, width, part) => {
        const box: NewNode = {
          key: "x",
          position: { x: 300, y: 300 },
          config: { variant: "box", dimensions: { width: 100, height: 60 } },
        };
        await renderSchematic([...NODES, box], EDGES);
        await zoomOut({ x: 700, y: 450 }, 40);
        const zoom = new DOMMatrix(viewOf()).a;
        expect(zoom).toBeLessThan(0.9);
        await waitFor(() => {
          const band = parseFloat(getComputedStyle(query(part)).strokeWidth);
          expect(band * zoom).toBeCloseTo(width, 1);
        });
      },
    );

    it("should hold for the ports of the symbol under the pointer", async () => {
      await renderSchematic(NODES, EDGES);
      const symbol = query('.react-flow__node[data-id="b"]');
      await userEvent.hover(symbol);
      await zoomOut(center(symbol), 20);
      expect(dotOf("b")).toBeCloseTo(1);
    });

    it("should hold for a snap guide during a drag", async () => {
      await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        [],
        { snap: { disabled: false, mode: "partner" } },
      );
      const from = body("b");
      const lead = { x: 0, y: 6 };
      const to = xy.translate(from, lead, {
        x: 0,
        y: port("a", "2").y - port("b", "1").y,
      });
      await step("pointerdown", from, 1);
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), to, 1);
      await zoomOut({ x: 700, y: 450 }, 20);
      const guide = getComputedStyle(query(".pluto-diagram__snap-guide--x"));
      expect(Number(guide.getPropertyValue("--pluto-diagram-zoom"))).toBeCloseTo(
        new DOMMatrix(viewOf()).a,
      );
      await step("pointerup", to, 0);
    });

    it("should hold for every free port while a person draws a pipe", async () => {
      await renderSchematic(NODES, EDGES);
      const from = port("a", "1");
      const to = xy.translate(from, { x: 0, y: -60 });
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      query(`.${CSS.BM("lines", "connecting")}`);
      await zoomOut(to, 20);
      expect(dotOf("b")).toBeCloseTo(1);
      await step("pointerup", to, 0);
    });
  });

  describe("flip", () => {
    it("should flip a valve in place, keep its line where it was, and undo in one step", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("ab", ["a", "2"], ["b", "1"])],
        ["a"],
      );
      const outlet = port("a", "2");
      const [start] = pointsOf("ab");
      await s.flip("x");
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.find((n) => n.key === "a")?.config).toMatchObject({
          mirrored: true,
          orientation: "left",
        });
        expect(ends(edges)).toEqual(["a:1>b:1"]);
      });
      // The inlet now sits where the outlet was, and the line still starts there.
      await waitFor(() => {
        expect(near(port("a", "1"), outlet)).toBe(true);
        expect(near(pointsOf("ab")[0], start)).toBe(true);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.find((n) => n.key === "a")?.config).toMatchObject({
          mirrored: false,
        });
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });
  });
});
