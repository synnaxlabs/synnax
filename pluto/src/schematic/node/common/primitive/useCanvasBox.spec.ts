// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactElement } from "react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { CSS } from "@/css";
import { Primitive } from "@/schematic/node/common/primitive";

interface Layout {
  zoom: number;
  // offset is where the element's border box starts in the root, in layout units.
  offset: xy.XY;
  border: number;
  padding: { x: number; y: number };
}

const ROOT_WIDTH = 200;
const ROOT_SCREEN = xy.construct(300, 100);
const WIDTH = 80;
const HEIGHT = 30;

const rect = (origin: xy.XY, width: number, height: number): DOMRect =>
  new DOMRect(origin.x, origin.y, width, height);

const define = (el: HTMLElement, props: Record<string, number>): void => {
  for (const [key, value] of Object.entries(props))
    Object.defineProperty(el, key, { configurable: true, value });
};

// jsdom does no layout, so each element reports the sizes a browser would give it under
// a diagram zoomed by a CSS transform: client rects scale and layout sizes do not.
const createSymbol = ({ zoom, offset, border, padding }: Layout): HTMLElement => {
  const root = document.createElement("div");
  root.className = CSS.B("symbol-primitive");
  root.getBoundingClientRect = () => rect(ROOT_SCREEN, ROOT_WIDTH * zoom, 50 * zoom);
  define(root, { offsetWidth: ROOT_WIDTH });
  const el = document.createElement("div");
  el.style.width = `${WIDTH}px`;
  el.style.height = `${HEIGHT}px`;
  el.style.padding = `${padding.y}px ${padding.x}px`;
  el.getBoundingClientRect = () =>
    rect(
      xy.translate(ROOT_SCREEN, xy.scale(offset, zoom)),
      WIDTH * zoom,
      HEIGHT * zoom,
    );
  define(el, {
    offsetWidth: WIDTH,
    offsetHeight: HEIGHT,
    clientLeft: border,
    clientTop: border,
    clientWidth: WIDTH - 2 * border,
    clientHeight: HEIGHT - 2 * border,
  });
  root.appendChild(el);
  document.body.appendChild(root);
  return el;
};

const measure = async (el: HTMLElement, position?: xy.XY): Promise<box.Box> => {
  const { result } = renderHook(() => Primitive.useCanvasBox(position));
  act(() => {
    result.current.ref(el);
  });
  await waitFor(() => expect(box.areaIsZero(result.current.box)).toBe(false));
  return result.current.box;
};

const LAYOUT: Layout = {
  zoom: 1,
  offset: xy.construct(20, 10),
  border: 1,
  padding: { x: 12, y: 2 },
};

// The content box sits inside the border and padding.
const CONTENT = box.construct(
  { x: 20 + 1 + 12, y: 10 + 1 + 2 },
  { width: WIDTH - 2 - 24, height: HEIGHT - 2 - 4 },
);

describe("Primitive.useCanvasBox", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("should be empty before the element mounts", () => {
    const { result } = renderHook(() => Primitive.useCanvasBox());
    expect(result.current.box).toEqual(box.ZERO);
  });

  it("should measure the content box inside the border and padding", async () => {
    expect(await measure(createSymbol(LAYOUT))).toEqual(CONTENT);
  });

  it("should measure in diagram units at any zoom", async () => {
    expect(await measure(createSymbol({ ...LAYOUT, zoom: 2.5 }))).toEqual(CONTENT);
  });

  it("should be empty while the symbol is hidden", async () => {
    const el = createSymbol(LAYOUT);
    const { result } = renderHook(() => Primitive.useCanvasBox());
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    const root = el.parentElement as HTMLElement;
    root.getBoundingClientRect = () => rect(xy.ZERO, 0, 0);
    define(root, { offsetWidth: 0 });
    el.getBoundingClientRect = () => rect(xy.ZERO, 0, 0);
    el.style.width = "0px";
    el.style.height = "0px";
    define(el, { offsetWidth: 0, offsetHeight: 0, clientWidth: 0, clientHeight: 0 });
    await waitFor(() => expect(result.current.box).toEqual(box.ZERO));
  });

  // A field above a readout can grow without resizing the readout's cell.
  it("should measure again when the element moves without resizing", async () => {
    const el = createSymbol(LAYOUT);
    const { result } = renderHook(() => Primitive.useCanvasBox());
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    const shift = xy.construct(0, 4);
    const moved = xy.translate(xy.translate(ROOT_SCREEN, LAYOUT.offset), shift);
    el.getBoundingClientRect = () => rect(moved, WIDTH, HEIGHT);
    (el.parentElement as HTMLElement).style.height = "54px";
    await waitFor(() =>
      expect(result.current.box).toEqual(box.translate(CONTENT, shift)),
    );
  });

  // createSlotted puts the element in a slot beside the body, as a node holds a
  // readout.
  const createSlotted = () => {
    const el = createSymbol(LAYOUT);
    const root = el.parentElement as HTMLElement;
    root.className = "react-flow__node";
    const slot = document.createElement("div");
    // The observer skips an element with no layout.
    define(slot, { offsetWidth: WIDTH, offsetHeight: HEIGHT });
    root.replaceChildren(slot);
    slot.appendChild(el);
    const shift = (by: xy.XY): void => {
      const moved = xy.translate(xy.translate(ROOT_SCREEN, LAYOUT.offset), by);
      el.getBoundingClientRect = () => rect(moved, WIDTH, HEIGHT);
    };
    return { el, slot, shift };
  };

  it("should measure from the node for an element beside the body", async () => {
    expect(await measure(createSlotted().el)).toEqual(CONTENT);
  });

  it("should measure again when the slot of the element grows", async () => {
    const { el, slot, shift } = createSlotted();
    const { result } = renderHook(() => Primitive.useCanvasBox());
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    const by = xy.construct(0, 20);
    shift(by);
    slot.style.height = "90px";
    await waitFor(() => expect(result.current.box).toEqual(box.translate(CONTENT, by)));
  });

  // A readout holds its number in a part of its box, and the box sits in a slot.
  it("should measure again when a slot around the element's box grows", async () => {
    const { el, slot, shift } = createSlotted();
    const holder = document.createElement("div");
    define(holder, { offsetWidth: WIDTH, offsetHeight: HEIGHT });
    slot.replaceChildren(holder);
    holder.appendChild(el);
    const { result } = renderHook(() => Primitive.useCanvasBox());
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    const by = xy.construct(0, 20);
    shift(by);
    slot.style.height = "90px";
    await waitFor(() => expect(result.current.box).toEqual(box.translate(CONTENT, by)));
  });

  it("should measure again when the layout changes and nothing resizes", async () => {
    const { el, shift } = createSlotted();
    const { result, rerender } = renderHook(
      ({ layout }) => Primitive.useCanvasBox(undefined, layout),
      { initialProps: { layout: "0 0 0 0" } },
    );
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    const by = xy.construct(0, -6);
    shift(by);
    rerender({ layout: "0 0 6 0" });
    expect(result.current.box).toEqual(box.translate(CONTENT, by));
  });

  // The minimum size of a slot keeps it open, so an item in it grows alone.
  it.each([
    ["sits beside it", false],
    ["joins its slot later", true],
  ])("should measure again when an item that %s grows", async (_, later) => {
    const { el, slot, shift } = createSlotted();
    const item = document.createElement("div");
    define(item, { offsetWidth: WIDTH, offsetHeight: HEIGHT });
    if (!later) slot.prepend(item);
    const { result, rerender } = renderHook(
      ({ layout }) => Primitive.useCanvasBox(undefined, layout),
      { initialProps: { layout: "readout" } },
    );
    act(() => {
      result.current.ref(el);
    });
    await waitFor(() => expect(result.current.box).toEqual(CONTENT));
    if (later) {
      slot.prepend(item);
      rerender({ layout: "label readout" });
    }
    const by = xy.construct(0, 20);
    shift(by);
    item.style.height = "90px";
    await waitFor(() => expect(result.current.box).toEqual(box.translate(CONTENT, by)));
  });

  it("should leave the first layout to the browser on mount", () => {
    const read = vi.spyOn(HTMLElement.prototype, "offsetWidth", "get");
    onTestFinished(() => read.mockRestore());
    const Readout = (): ReactElement =>
      createElement("div", { ref: Primitive.useCanvasBox(undefined, "0 0 0 0").ref });
    render(
      createElement("div", { className: "react-flow__node" }, createElement(Readout)),
    );
    expect(read).not.toHaveBeenCalled();
  });

  // A primitive sits inside the node's border, whose width depends on the screen.
  it("should measure from the node around a primitive", async () => {
    const el = createSymbol(LAYOUT);
    const primitive = el.parentElement as HTMLElement;
    const border = 0.5;
    const node = document.createElement("div");
    node.className = "react-flow__node";
    node.getBoundingClientRect = () =>
      rect(
        xy.translate(ROOT_SCREEN, xy.construct(-border)),
        ROOT_WIDTH + 2 * border,
        50 + 2 * border,
      );
    define(node, { offsetWidth: ROOT_WIDTH + 2 * border });
    document.body.replaceChildren(node);
    node.appendChild(primitive);
    expect(await measure(el)).toEqual(box.translate(CONTENT, xy.construct(border)));
  });

  it("should throw for an element outside a symbol", () => {
    const { result } = renderHook(() => Primitive.useCanvasBox());
    expect(() => result.current.ref(document.createElement("div"))).toThrow(
      "useCanvasBox needs an element inside a symbol primitive or a node",
    );
  });

  it("should place the box at the node's position", async () => {
    const position = xy.construct(400, -50);
    expect(await measure(createSymbol(LAYOUT), position)).toEqual(
      box.translate(CONTENT, position),
    );
  });
});
