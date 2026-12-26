// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { Lines } from "@/schematic/edge/common/lines";

const line = (key: string, y = 0): Lines.Line => ({
  key,
  points: [
    { x: 0, y },
    { x: 100, y },
  ],
  bridges: [],
  gaps: [],
  draw: "tube",
  strokeWidth: 2,
  width: 10,
  labels: [],
});

/** laid returns a layout that holds only the lines and the given parts. */
const laid = (lines: Lines.Line[], parts?: Partial<Lines.Layout>): Lines.Layout => ({
  lines,
  bodies: new Map(),
  meets: new Map(),
  unrouted: new Set(),
  ...parts,
});

const DRAFT: Lines.Draft = {
  source: { node: "a", handle: { position: { x: 0, y: 0 }, orientation: "right" } },
  bends: [{ x: 50, y: 0 }],
  target: null,
  invalid: false,
};

describe("Lines.createStore", () => {
  it("publishes unchanged commits separately and detaches each listener", () => {
    const store = Lines.createStore();
    const committed = vi.fn();
    const changed = vi.fn();
    const stop = store.subscribeCommit(committed);
    const detach = store.subscribe(changed);
    store.commit(laid([line("a")]));
    store.commit(laid([line("a")]));
    expect(committed).toHaveBeenCalledTimes(2);
    expect(changed).toHaveBeenCalledTimes(1);
    stop();
    detach();
    store.commit(laid([]));
    expect(committed).toHaveBeenCalledTimes(2);
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("should keep the identity of a line that did not change", () => {
    const store = Lines.createStore();
    store.commit(laid([line("a"), line("b")]));
    const a = store.line("a");
    store.commit(laid([line("a"), line("b", 10)]));
    expect(store.line("a")).toBe(a);
    expect(store.line("b")?.points[0].y).toBe(10);
  });

  it("should notify only when a line changes", () => {
    const store = Lines.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.commit(laid([line("a")]));
    store.commit(laid([line("a")]));
    expect(onChange).toHaveBeenCalledTimes(1);
    store.commit(laid([]));
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(store.line("a")).toBeUndefined();
  });

  it("should notify commit listeners on each commit, also one that changes no line", () => {
    const store = Lines.createStore();
    const onCommit = vi.fn();
    const unsubscribe = store.subscribeCommit(onCommit);
    store.commit(laid([line("a")]));
    store.commit(laid([line("a")]));
    expect(onCommit).toHaveBeenCalledTimes(2);
    unsubscribe();
    store.commit(laid([]));
    expect(onCommit).toHaveBeenCalledTimes(2);
  });

  it("should report the lines the last commit found no path for", () => {
    const store = Lines.createStore();
    store.commit(laid([line("a")], { unrouted: new Set(["b"]) }));
    expect(store.unrouted("b")).toBe(true);
    expect(store.unrouted("a")).toBe(false);
    store.commit(laid([line("a"), line("b")]));
    expect(store.unrouted("b")).toBe(false);
  });

  it("should hold the symbols that the last commit laid the lines around", () => {
    const store = Lines.createStore();
    expect(store.bodies().size).toBe(0);
    const bodies = new Map<string, Lines.Body>([
      ["a", { key: "a", box: box.ZERO, routing: "around", keepouts: [] }],
    ]);
    store.commit(laid([line("a")], { bodies }));
    expect(store.bodies()).toBe(bodies);
  });

  it("should hold where the lines at each junction meet", () => {
    const store = Lines.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.commit(laid([line("a")], { meets: new Map([["j", { x: -4, y: 2 }]]) }));
    expect(store.meet("j")).toEqual({ x: -4, y: 2 });
    store.commit(laid([line("a")], { meets: new Map([["j", { x: -4, y: 2 }]]) }));
    expect(onChange).toHaveBeenCalledTimes(1);
    store.commit(laid([line("a")]));
    expect(store.meet("j")).toBeUndefined();
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should keep the point of a junction whose meet stays when another moves", () => {
    const store = Lines.createStore();
    store.commit(
      laid([line("a")], {
        meets: new Map([
          ["j", { x: -4, y: 2 }],
          ["k", { x: 1, y: 1 }],
        ]),
      }),
    );
    const kept = store.meet("j");
    store.commit(
      laid([line("a")], {
        meets: new Map([
          ["j", { x: -4, y: 2 }],
          ["k", { x: 3, y: 1 }],
        ]),
      }),
    );
    expect(store.meet("j")).toBe(kept);
    expect(store.meet("k")).toEqual({ x: 3, y: 1 });
  });

  it("should notify input listeners when the draft changes", () => {
    const store = Lines.createStore();
    const onInput = vi.fn();
    store.subscribeInput(onInput);
    store.setDraft(DRAFT);
    store.setDraft({ ...DRAFT });
    expect(onInput).toHaveBeenCalledTimes(1);
    store.setDraft(null);
    expect(onInput).toHaveBeenCalledTimes(2);
    expect(store.draft()).toBeNull();
  });

  it("should hold a dragged path until the drag is released", () => {
    const store = Lines.createStore();
    const onInput = vi.fn();
    store.subscribeInput(onInput);
    const bends = [{ x: 20, y: 0 }];
    store.drag("a", bends);
    expect(store.dragged("a")).toEqual(bends);
    store.release("a");
    store.release("a");
    expect(store.dragged("a")).toBeUndefined();
    expect(onInput).toHaveBeenCalledTimes(2);
  });

  it("should hold slid labels until the drag is released", () => {
    const store = Lines.createStore();
    const onInput = vi.fn();
    store.subscribeInput(onInput);
    const positions = [
      { along: 0.25, below: false },
      { along: 0.75, below: true },
    ];
    store.slide("a", positions);
    expect(store.slid("a")).toEqual(positions);
    store.release("a");
    store.release("a");
    expect(store.slid("a")).toBeUndefined();
    expect(onInput).toHaveBeenCalledTimes(2);
  });

  it("should hold the junction under the pointer and notify only when it changes", () => {
    const store = Lines.createStore();
    const onHot = vi.fn();
    const onInput = vi.fn();
    store.subscribeHot(onHot);
    store.subscribeInput(onInput);
    expect(store.hot()).toBeNull();
    store.setHot("j");
    store.setHot("j");
    expect(store.hot()).toBe("j");
    store.setHot(null);
    expect(store.hot()).toBeNull();
    expect(onHot).toHaveBeenCalledTimes(2);
    expect(onInput).not.toHaveBeenCalled();
  });
});
