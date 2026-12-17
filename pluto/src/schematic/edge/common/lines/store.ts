// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { deep, xy } from "@synnaxlabs/x";

import type { End, Line } from "@/schematic/edge/common/lines/layout";
import type { Pen } from "@/schematic/edge/common/pen";

/** DRAFT is the key of the line a person is drawing. */
export const DRAFT = "pluto-lines-draft";

/** Draft is the line a person is drawing from a handle. */
export interface Draft {
  source: End;
  /** bends are the corners placed so far, then the preview toward the cursor. */
  bends: xy.XY[];
  /** target is the handle under the cursor. Null ends the line at its last bend. */
  target: End | null;
  /** invalid draws the draft in the error color, as when it runs through a symbol. */
  invalid: boolean;
  /** replaces is the key of the pipe the draft redraws, which hides meanwhile. */
  replaces?: string;
  /** branches is the key of the pipe a branch leaves, whose look the draft takes. */
  branches?: string;
  /** tees are where new tees form when the person lets go. */
  tees?: xy.XY[];
  /** heals is the key of the junction that goes away when the person lets go. */
  heals?: string;
}

/**
 * Store holds the drawn lines of a schematic, and the inputs that change them while a
 * person draws: the draft line and the paths being dragged.
 */
export interface Store {
  /** subscribe notifies when a line changes. */
  subscribe: (onChange: () => void) => () => void;
  get: () => Line[];
  /** drawn includes the open arms of a tee, which take no line gestures. */
  drawn: () => Line[];
  line: (key: string) => Line | undefined;
  /** meet returns where the lines at a junction or line part meet, from its center. */
  meet: (key: string) => xy.XY | undefined;
  /** unrouted returns whether the last commit found no path for the line. */
  unrouted: (key: string) => boolean;
  /** commit swaps in new lines, where they meet at each junction and line part, and the
   * lines with no path. Lines that did not change keep their identity. */
  commit: (next: Line[], meets?: Map<string, xy.XY>, unrouted?: Set<string>) => void;
  /** subscribeCommit notifies after each commit, also one that changes no line. */
  subscribeCommit: (onCommit: () => void) => () => void;
  /** subscribeInput notifies when the draft or a dragged path changes. */
  subscribeInput: (onChange: () => void) => () => void;
  draft: () => Draft | null;
  setDraft: (draft: Draft | null) => void;
  /** subscribeGuides notifies when the snap guides change. */
  subscribeGuides: (onChange: () => void) => () => void;
  /** guides show what the cursor snapped to while a person draws or slides a line. */
  guides: () => Pen.Guide[];
  setGuides: (guides: Pen.Guide[]) => void;
  /** dragged returns the corners a person is dragging a line onto. */
  dragged: (key: string) => xy.XY[] | undefined;
  drag: (key: string, bends: xy.XY[]) => void;
  /** slid returns where a person is sliding the label copies of a line to. */
  slid: (key: string) => schematic.EdgeLabelPosition[] | undefined;
  slide: (key: string, positions: schematic.EdgeLabelPosition[]) => void;
  /** release drops the dragged path and the slid labels of a line. */
  release: (key: string) => void;
  /** subscribeHot notifies when the junction under the pointer changes. */
  subscribeHot: (onChange: () => void) => () => void;
  /** hot is the key of the junction under the pointer, whose lines follow its drag. */
  hot: () => string | null;
  setHot: (key: string | null) => void;
}

export const createStore = (): Store => {
  let lines: Line[] = [];
  let drawn: Line[] = [];
  let byKey = new Map<string, Line>();
  let meets = new Map<string, xy.XY>();
  let pathless = new Set<string>();
  let draft: Draft | null = null;
  let draftSignature = "null";
  let guides: Pen.Guide[] = [];
  let guidesSignature = "[]";
  const guideListeners = new Set<() => void>();
  let hot: string | null = null;
  const hotListeners = new Set<() => void>();
  const dragged = new Map<string, xy.XY[]>();
  const slid = new Map<string, schematic.EdgeLabelPosition[]>();
  const outputs = new Set<() => void>();
  const commits = new Set<() => void>();
  const inputs = new Set<() => void>();
  const listen = (set: Set<() => void>, f: () => void): (() => void) => {
    set.add(f);
    return () => set.delete(f);
  };
  const notify = (set: Set<() => void>): void => set.forEach((f) => f());
  return {
    subscribe: (f) => listen(outputs, f),
    get: () => lines,
    drawn: () => drawn,
    line: (key) => byKey.get(key),
    meet: (key) => meets.get(key),
    unrouted: (key) => pathless.has(key),
    commit: (next, nextMeets = new Map(), unrouted = new Set()) => {
      pathless = unrouted;
      // A junction whose meet stays keeps the same point, so its grip draws again only
      // when it moves.
      let changed = next.length !== drawn.length || nextMeets.size !== meets.size;
      const keptMeets = new Map<string, xy.XY>();
      for (const [key, at] of nextMeets) {
        const prev = meets.get(key);
        const kept = prev != null && xy.equals(prev, at) ? prev : at;
        if (kept !== prev) changed = true;
        keptMeets.set(key, kept);
      }
      const nextByKey = new Map<string, Line>();
      let hasOpenArms = false;
      const nextLines = next.map((line, i) => {
        const prev = byKey.get(line.key);
        const kept = prev != null && deep.equal(prev, line) ? prev : line;
        if (kept !== drawn[i]) changed = true;
        if (kept.openArm) hasOpenArms = true;
        nextByKey.set(line.key, kept);
        return kept;
      });
      if (changed) {
        drawn = nextLines;
        lines = hasOpenArms ? drawn.filter((line) => !line.openArm) : drawn;
        byKey = nextByKey;
        meets = keptMeets;
        notify(outputs);
      }
      notify(commits);
    },
    subscribeCommit: (f) => listen(commits, f),
    subscribeInput: (f) => listen(inputs, f),
    draft: () => draft,
    setDraft: (next) => {
      const signature = JSON.stringify(next);
      if (signature === draftSignature) return;
      draftSignature = signature;
      draft = next;
      notify(inputs);
    },
    subscribeGuides: (f) => listen(guideListeners, f),
    guides: () => guides,
    setGuides: (next) => {
      const signature = JSON.stringify(next);
      if (signature === guidesSignature) return;
      guidesSignature = signature;
      guides = next;
      notify(guideListeners);
    },
    dragged: (key) => dragged.get(key),
    drag: (key, bends) => {
      dragged.set(key, bends);
      notify(inputs);
    },
    slid: (key) => slid.get(key),
    slide: (key, positions) => {
      slid.set(key, positions);
      notify(inputs);
    },
    release: (key) => {
      const a = dragged.delete(key);
      const b = slid.delete(key);
      if (a || b) notify(inputs);
    },
    subscribeHot: (f) => listen(hotListeners, f),
    hot: () => hot,
    setHot: (next) => {
      if (next === hot) return;
      hot = next;
      notify(hotListeners);
    },
  };
};
