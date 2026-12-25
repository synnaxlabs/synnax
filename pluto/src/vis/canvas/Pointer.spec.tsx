// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { act, fireEvent, render as rtlRender, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, assert, beforeEach, describe, expect, it, vi } from "vitest";

import { render } from "@/testutil";
import { Canvas } from "@/vis/canvas";
import type { render as visRender } from "@/vis/render";

const A = ["a"];
const B = ["b"];

const Target = ({ path, id }: { path: string[]; id: string }): ReactElement => (
  <div data-testid={id} ref={Canvas.usePointer(path)}>
    <button data-testid={`${id}-child`} />
  </div>
);

const at = (x: number, y: number) => ({ clientX: x, clientY: y });

const rawUpdate = (el: HTMLElement, x: number, y: number): void => {
  fireEvent(el, new MouseEvent("pointerrawupdate", { bubbles: true, ...at(x, y) }));
};

const nextFrame = (): void =>
  act(() => {
    vi.advanceTimersToNextFrame();
  });

const mount = () => {
  const result = render(
    <>
      <Target path={A} id="a" />
      <Target path={B} id="b" />
    </>,
    { render: true },
  );
  const { pointer } = result.providers.render ?? {};
  assert(pointer != null);
  const sent: visRender.PointerState[] = [];
  pointer.onChange((s) => sent.push(s));
  return {
    a: result.getByTestId("a"),
    aChild: result.getByTestId("a-child"),
    b: result.getByTestId("b"),
    pointer,
    sent,
  };
};

describe("Canvas.Pointer", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    // The canvas starts 100 px from the left and 50 px from the top of the window.
    vi.spyOn(document.body, "getBoundingClientRect").mockImplementation(
      mockBoundingClientRect(50, 100, 800, 600),
    );
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("should send the first move at once, in canvas pixels", async () => {
    const { a, pointer } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 30, y: 40 }, target: A }),
    );
  });

  it("should send the later moves of a frame once, with the latest point", async () => {
    const { a, pointer, sent } = mount();
    fireEvent.pointerMove(a, at(110, 60));
    fireEvent.pointerMove(a, at(120, 70));
    fireEvent.pointerMove(a, at(130, 90));
    await waitFor(() => expect(sent).toHaveLength(1));
    nextFrame();
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 30, y: 40 }, target: A }),
    );
    expect(sent.map((s) => s.position)).toEqual([
      { x: 10, y: 10 },
      { x: 30, y: 40 },
    ]);
  });

  it("should send a pending move at once on a press", async () => {
    const { a, pointer } = mount();
    fireEvent.pointerMove(a, at(110, 60));
    fireEvent.pointerMove(a, at(130, 90));
    fireEvent.pointerDown(a, at(130, 90));
    await waitFor(() => expect(pointer.value.position).toEqual({ x: 30, y: 40 }));
  });

  it("should send the point of a press with no move before it at once", async () => {
    const { a, pointer, sent } = mount();
    fireEvent.pointerDown(a, at(130, 90));
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 30, y: 40 }, target: A }),
    );
    expect(sent).toHaveLength(1);
  });

  it("should clear the pointer when it leaves its target", async () => {
    const { a, pointer } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    nextFrame();
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    fireEvent.pointerLeave(a);
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: null, target: null }),
    );
  });

  it("should clear the pointer while it is over a child of its target", async () => {
    const { a, aChild, pointer } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    nextFrame();
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    fireEvent.pointerMove(aChild, at(140, 90));
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: null, target: null }),
    );
    fireEvent.pointerMove(a, at(150, 90));
    nextFrame();
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 50, y: 40 }, target: A }),
    );
  });

  it("should clear the pointer on a raw update over a child of its target", async () => {
    const { a, aChild, pointer } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    nextFrame();
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    rawUpdate(aChild, 140, 90);
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: null, target: null }),
    );
  });

  it("should not send the point of a press on a child of its target", async () => {
    const { a, aChild, pointer, sent } = mount();
    fireEvent.pointerDown(aChild, at(140, 90));
    fireEvent.pointerDown(a, at(130, 90));
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    expect(sent).toHaveLength(1);
  });

  it("should send the next target when the pointer moves from one to another", async () => {
    const { a, b, pointer } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    nextFrame();
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    fireEvent.pointerLeave(a);
    fireEvent.pointerMove(b, at(140, 90));
    nextFrame();
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 40, y: 40 }, target: B }),
    );
  });

  it("should drop a move to a target that the pointer leaves before the frame", async () => {
    const { a, b, pointer, sent } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    await waitFor(() => expect(pointer.value.target).toEqual(A));
    fireEvent.pointerMove(b, at(140, 90));
    fireEvent.pointerLeave(b);
    nextFrame();
    expect(pointer.value.target).toEqual(A);
    expect(sent).toHaveLength(1);
  });

  it("should send a raw update at once and skip the pointermove after it", async () => {
    const { a, pointer, sent } = mount();
    fireEvent.pointerMove(a, at(110, 60));
    await waitFor(() => expect(sent).toHaveLength(1));
    nextFrame();
    rawUpdate(a, 130, 90);
    await waitFor(() => expect(sent).toHaveLength(2));
    fireEvent.pointerMove(a, at(120, 70));
    nextFrame();
    fireEvent.pointerMove(a, at(140, 90));
    nextFrame();
    await waitFor(() => expect(pointer.value.position).toEqual({ x: 40, y: 40 }));
    expect(sent.map((s) => s.position)).toEqual([
      { x: 10, y: 10 },
      { x: 30, y: 40 },
      { x: 40, y: 40 },
    ]);
  });

  it("should ignore a raw update over a target no pointermove has reached", async () => {
    const { a, b, pointer, sent } = mount();
    fireEvent.pointerMove(a, at(130, 90));
    await waitFor(() => expect(sent).toHaveLength(1));
    nextFrame();
    rawUpdate(b, 140, 90);
    fireEvent.pointerLeave(a);
    nextFrame();
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: null, target: null }),
    );
    expect(sent.map((s) => s.target)).toEqual([A, null]);
  });

  it("should send the first pointermove after a leave that ended a raw update", async () => {
    const { a, pointer, sent } = mount();
    fireEvent.pointerMove(a, at(110, 60));
    nextFrame();
    rawUpdate(a, 130, 90);
    fireEvent.pointerLeave(a);
    nextFrame();
    await waitFor(() => expect(pointer.value.target).toBeNull());
    fireEvent.pointerMove(a, at(140, 90));
    await waitFor(() =>
      expect(pointer.value).toEqual({ position: { x: 40, y: 40 }, target: A }),
    );
    expect(sent.at(-1)?.target).toEqual(A);
  });

  it("should throw when no Canvas.Pointer is above it", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    expect(() => rtlRender(<Target path={A} id="a" />)).toThrow(
      "Canvas.usePointer must be used within Canvas.Pointer",
    );
  });
});
