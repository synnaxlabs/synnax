// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic, Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Theming } from "@synnaxlabs/lyra/theming";
import {
  type direction,
  type location,
  sleep,
  TimeSpan,
  uuid,
  xy,
} from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { type ReactElement, useEffect, useState } from "react";
import { expect, vi } from "vitest";
import { page } from "vitest/browser";

import type { aether } from "@/aether/aether";
import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import { TestProvider } from "@/schematic/control/testutil";
import { PartsMenu } from "@/schematic/testutil";
import type { telem } from "@/telem/aether";
import type { TestControl } from "@/telem/control/parts/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { backdrop } from "@/vis/backdrop/aether";
import { button } from "@/vis/button/aether";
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

export const client = createTestClient();

export type NewNode = NonNullable<schematic.New["nodes"]>[number];

export type NewEdge = NonNullable<schematic.New["edges"]>[number];

export const valve = (
  key: string,
  position: xy.XY,
  orientation: location.Outer = "left",
): NewNode => ({
  key,
  position,
  config: { variant: "symbol", spec: { type: "builtin", name: "valve" }, orientation },
});

/** tank is a tank 120 px wide and 180 px tall with the nozzles it places. */
export const tank = (
  key: string,
  position: xy.XY,
  nozzles: Record<string, schematic.Nozzle> = {},
): NewNode => ({
  key,
  position,
  config: { variant: "tank", dimensions: { width: 120, height: 180 }, nozzles },
});

/** part is a flame arrestor, a line part whose pipes run on under it. */
export const part = (key: string, position: xy.XY): NewNode => ({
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
export const BOXES: Record<string, { width: number; height: number; at: xy.XY }> = {
  agitator: { width: 70.4, height: 68.8, at: { x: 0.5, y: 0.01 } },
  anchor_agitator: { width: 69.6, height: 69.6, at: { x: 0.5, y: 0.02 } },
  side_entry_agitator: { width: 69.6, height: 69.6, at: { x: 0.02, y: 0.5 } },
};

/** laid returns a length as the page lays it out, in steps of 1/64 px. */
export const laid = (v: number): number => Math.floor(v * 64) / 64;

/** agitator is an agitator of the built-in with the name, whose mount sits at mount.
 * A node draws its box 1 px in from its position. */
export const agitator = (
  key: string,
  mount: xy.XY,
  name: string = "agitator",
): NewNode => {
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
export const junction = (key: string, at: xy.XY, name = "cross_junction"): NewNode => ({
  key,
  position: xy.translate(at, { x: -16, y: -16 }),
  config: {
    variant: "symbol",
    spec: { type: "builtin", name },
    orientation: "left",
  },
});

export const pipe = (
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

export interface Keys {
  altKey?: boolean;
  ctrlKey?: boolean;
  shiftKey?: boolean;
}

/** fire sends a pointer event to whatever is drawn at a point, then the mouse event a
 * browser sends after it unless a handler prevents it. */
export const fire = (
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

export const frame = async (): Promise<void> =>
  await new Promise((resolve) => requestAnimationFrame(() => resolve()));

export const step = async (
  type: keyof typeof MOUSE,
  at: xy.XY,
  buttons: number,
  keys: Keys = {},
): Promise<void> =>
  await act(async () => {
    fire(type, at, buttons, keys);
    await frame();
  });

export const STEPS = 8;

/** glide moves the pointer in even steps, so each frame sees the motion. */
export const glide = async (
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

export const drag = async (from: xy.XY, to: xy.XY, keys: Keys = {}): Promise<void> => {
  await step("pointerdown", from, 1, keys);
  await glide(from, to, 1, keys);
  await step("pointerup", to, 0, keys);
};

/** pausedDrag drags with a stop halfway, longer than the window that joins moves. */
export const pausedDrag = async (
  from: xy.XY,
  to: xy.XY,
  keys: Keys = {},
): Promise<void> => {
  const half = xy.translate(from, xy.scale(xy.sub(to, from), 0.5));
  await step("pointerdown", from, 1, keys);
  await glide(from, half, 1, keys);
  await act(async () => await sleep.sleep(TimeSpan.milliseconds(600)));
  await glide(half, to, 1, keys);
  await step("pointerup", to, 0, keys);
};

export const click = async (at: xy.XY): Promise<void> => {
  await step("pointerdown", at, 1);
  await step("pointerup", at, 0);
};

/** boxDrag drags out a selection box, which takes Alt in the zoom mode of the specs. */
export const boxDrag = async (from: xy.XY, to: xy.XY): Promise<void> => {
  fireEvent.keyDown(document, { key: "Alt", code: "AltLeft" });
  await drag(from, to, { altKey: true });
  fireEvent.keyUp(document, { key: "Alt", code: "AltLeft" });
};

/** tap presses and lets go in place, then sends the click a browser sends after. */
export const tap = async (at: xy.XY, keys: Keys = {}): Promise<void> => {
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

export const rightClick = async (at: xy.XY): Promise<void> =>
  await act(async () => {
    fireEvent.contextMenu(document.elementFromPoint(at.x, at.y) ?? document.body, {
      clientX: at.x,
      clientY: at.y,
    });
    await frame();
  });

export const press = async (key: string, keys: Keys = {}): Promise<void> =>
  await act(async () => {
    (document.activeElement ?? document.body).dispatchEvent(
      new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...keys }),
    );
    await frame();
  });

export const center = (el: Element): xy.XY => {
  const r = el.getBoundingClientRect();
  return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
};

/** grab returns a point on the resize control of node that no handle covers. */
export const grab = (node: string, control: string): xy.XY => {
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

export const query = (selector: string): Element => {
  const el = document.querySelector(selector);
  if (el == null) throw new Error(`the schematic drew nothing at ${selector}`);
  return el;
};

const OPENED = `.${CSS.BM("diagram", "opened")}`;

/** isOpened returns whether the schematic has opened, which gives it its layers. */
export const isOpened = (): boolean => document.querySelector(OPENED) != null;

/** opened waits until the schematic has opened. */
export const opened = async (): Promise<void> => {
  await waitFor(() => query(OPENED));
};

export const port = (node: string, param: string): xy.XY =>
  center(query(`.react-flow__handle[data-nodeid="${node}"][data-handleid="${param}"]`));

export const body = (node: string): xy.XY =>
  center(query(`.react-flow__node[data-id="${node}"]`));

/** pointsIn returns the points of a path on the screen. */
export const pointsIn = (path: SVGPathElement): xy.XY[] => {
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
export const pointsOf = (edge: string): xy.XY[] =>
  pointsIn(query(`.react-flow__edge[data-id="${edge}"] path`) as SVGPathElement);

export const midpoint = (edge: string): xy.XY => {
  const [a, b] = pointsOf(edge);
  return xy.average(a, b);
};

/** flowOf returns where the origin of the diagram sits on the screen, and its zoom. */
const flowOf = (): { origin: xy.XY; zoom: number } => {
  const viewport = query(".react-flow__viewport") as HTMLElement;
  const m = new DOMMatrix(getComputedStyle(viewport).transform);
  const r = viewport.parentElement!.getBoundingClientRect();
  return { origin: { x: r.left + m.e, y: r.top + m.f }, zoom: m.a };
};

/** toFlow converts a point on the screen to the coordinates of the diagram. */
export const toFlow = (p: xy.XY): xy.XY => {
  const { origin, zoom } = flowOf();
  return xy.scale(xy.sub(p, origin), 1 / zoom);
};

/** toScreen converts a point of the diagram to where it sits on the screen. */
export const toScreen = (p: xy.XY): xy.XY => {
  const { origin, zoom } = flowOf();
  return xy.translate(origin, xy.scale(p, zoom));
};

export const near = (a: xy.XY, b: xy.XY): boolean => xy.distance(a, b) < 1;

/** viewOf returns the transform of the view, which a fit changes. */
export const viewOf = (): string =>
  getComputedStyle(query(".react-flow__viewport")).transform;

// React Flow zooms ten times as far for the same pinch step on macOS.
const PINCH = navigator.userAgent.includes("Mac") ? 1 : 10;

/** pinchOut sends one step of a pinch that zooms the view out around a point. */
export const pinchOut = async (at: xy.XY, deltaY = 100): Promise<void> =>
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

/**
 * zoomOut zooms the view out around a point, as a pinch does. The view opens fitted, so
 * a fit after it moves the view.
 * @returns the transform of the view after the zoom.
 */
export const zoomOut = async (at: xy.XY, deltaY = 100): Promise<string> => {
  const before = viewOf();
  await pinchOut(at, deltaY);
  await waitFor(() => expect(viewOf()).not.toEqual(before));
  return viewOf();
};

/** selectedKeys returns the keys of the selected symbols and lines, sorted. */
export const selectedKeys = (): string[] =>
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
export const boxSelect = async (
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
export const pixels = async (points: xy.XY[]): Promise<number[][]> => {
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

export interface Rendered {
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
  /** Starts a drag of the items from outside the schematic, with no drop. */
  lift: (items: Haul.Item[]) => Promise<void>;
  /** Starts a drag of the channels from outside the schematic, with no drop. */
  drag: (channels: number[]) => Promise<void>;
  onSelectionChange: ReturnType<
    typeof vi.fn<NonNullable<Schematic.SchematicProps["onSelectionChange"]>>
  >;
  edit: () => void;
  /** toggleVisible hides the schematic, as a switch to another tab does, or shows it
   * again. */
  toggleVisible: () => void;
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

export interface RenderOptions {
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

export const renderSchematic = async (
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
      ...button.REGISTRY,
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
    const [visible, setVisible] = useState(true);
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
            <button
              type="button"
              onClick={() => setVisible((v) => !v)}
              style={{ position: "fixed", bottom: 0, left: 180 }}
            >
              Hide or show
            </button>
            <Schematic.Schematic
              editable={edit}
              visible={visible}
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
  // Opening draws the canvas once more, which must not land in the middle of a spec.
  await opened();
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
  const lift = async (items: Haul.Item[]): Promise<void> => {
    hauled = items;
    await act(async () => {
      fireEvent.dragStart(screen.getByLabelText("Channels"), {
        dataTransfer: new DataTransfer(),
      });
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
    lift,
    drag: async (channels) =>
      await lift(channels.map((key) => Channel.createHaulItem(key))),
    onSelectionChange,
    edit: () => fireEvent.click(screen.getByText("Edit")),
    toggleVisible: () => fireEvent.click(screen.getByText("Hide or show")),
    order: async (step) => await arranged((a) => a.order(step)),
    flip: async (dir) => await arranged((a) => a.flip(dir)),
    change: async (name) => await arranged((a) => a.change(name)),
    hovered: () => {
      if (arrange.current == null) throw new Error("the schematic is not drawn");
      return arrange.current.hovered();
    },
  };
};

export const ends = (edges: schematic.Edge[]): string[] =>
  edges
    .map((e) => `${e.source.node}:${e.source.param}>${e.target.node}:${e.target.param}`)
    .sort();

/** GROUPED holds a pipe from a to b that lies over the box of their group g. */
export const GROUPED: NewNode[] = [
  { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
  { ...valve("a", { x: 100, y: 100 }), parent: "g" },
  { ...valve("b", { x: 300, y: 100 }), parent: "g" },
  valve("d", { x: 300, y: 300 }),
];

/** FRAME is a frame symbol around a and b, whose middle takes no press. */
export const FRAME: NewNode = {
  key: "f",
  position: { x: 60, y: 40 },
  config: { variant: "box", dimensions: { width: 700, height: 180 } },
};

export const nodesOf = async (
  s: Rendered,
  count: number,
): Promise<schematic.Node[]> => {
  let nodes: schematic.Node[] = [];
  await waitFor(async () => {
    nodes = (await s.stored()).nodes;
    expect(nodes).toHaveLength(count);
  });
  return nodes;
};

export const focusCanvas = (): void =>
  (query(".pluto-diagram__container") as HTMLElement).focus();

export const pressDuplicate = async (): Promise<void> =>
  await act(async () => {
    const target = document.activeElement ?? document.body;
    fireEvent.keyDown(target, { key: "Control", code: "ControlLeft", ctrlKey: true });
    fireEvent.keyDown(target, { key: "d", code: "KeyD", ctrlKey: true });
    fireEvent.keyUp(target, { key: "d", code: "KeyD", ctrlKey: true });
    fireEvent.keyUp(target, { key: "Control", code: "ControlLeft" });
    await frame();
  });

/** copyAndPaste copies the selection and pastes it at the pointer, through the
 * clipboard events. */
export const copyAndPaste = async (): Promise<void> =>
  await act(async () => {
    // A fireEvent call copies its clipboardData, so the events are built here to share
    // one.
    const clipboardData = new DataTransfer();
    const target = query(".pluto-diagram__container");
    for (const type of ["copy", "paste"])
      target.dispatchEvent(
        new ClipboardEvent(type, { bubbles: true, cancelable: true, clipboardData }),
      );
    await frame();
  });
