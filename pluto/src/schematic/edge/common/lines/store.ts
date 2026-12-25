// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { deep, observe, xy } from "@synnaxlabs/x";

import type {
  Body,
  End,
  LayoutParams,
  Line,
} from "@/schematic/edge/common/lines/layout";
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
  /** branches is the key of the pipe whose look the draft takes at a tee. */
  branches?: string;
  /** join describes the cut on the pipe under the cursor. */
  join?: LayoutParams["join"];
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
  /** bodies returns the symbols that the last commit laid the lines around. */
  bodies: () => ReadonlyMap<string, Body>;
  /** commit swaps in new lines, where they meet at each junction and line part, the
   * lines with no path, and the symbols. Lines that did not change keep their
   * identity. */
  commit: (
    next: Line[],
    meets?: Map<string, xy.XY>,
    unrouted?: Set<string>,
    bodies?: ReadonlyMap<string, Body>,
  ) => void;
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
  let bodies: ReadonlyMap<string, Body> = new Map();
  let draft: Draft | null = null;
  let draftSignature = "null";
  let guides: Pen.Guide[] = [];
  let guidesSignature = "[]";
  const guideListeners = new observe.Observer<void>();
  let hot: string | null = null;
  const hotListeners = new observe.Observer<void>();
  const dragged = new Map<string, xy.XY[]>();
  const slid = new Map<string, schematic.EdgeLabelPosition[]>();
  const outputs = new observe.Observer<void>();
  const commits = new observe.Observer<void>();
  const inputs = new observe.Observer<void>();
  return {
    subscribe: (f) => outputs.onChange(f),
    get: () => lines,
    drawn: () => drawn,
    line: (key) => byKey.get(key),
    meet: (key) => meets.get(key),
    unrouted: (key) => pathless.has(key),
    bodies: () => bodies,
    commit: (
      next,
      nextMeets = new Map(),
      unrouted = new Set(),
      nextBodies = new Map(),
    ) => {
      pathless = unrouted;
      bodies = nextBodies;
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
        outputs.notify();
      }
      commits.notify();
    },
    subscribeCommit: (f) => commits.onChange(f),
    subscribeInput: (f) => inputs.onChange(f),
    draft: () => draft,
    setDraft: (next) => {
      const signature = JSON.stringify(next);
      if (signature === draftSignature) return;
      draftSignature = signature;
      draft = next;
      inputs.notify();
    },
    subscribeGuides: (f) => guideListeners.onChange(f),
    guides: () => guides,
    setGuides: (next) => {
      const signature = JSON.stringify(next);
      if (signature === guidesSignature) return;
      guidesSignature = signature;
      guides = next;
      guideListeners.notify();
    },
    dragged: (key) => dragged.get(key),
    drag: (key, bends) => {
      dragged.set(key, bends);
      inputs.notify();
    },
    slid: (key) => slid.get(key),
    slide: (key, positions) => {
      slid.set(key, positions);
      inputs.notify();
    },
    release: (key) => {
      const a = dragged.delete(key);
      const b = slid.delete(key);
      if (a || b) inputs.notify();
    },
    subscribeHot: (f) => hotListeners.onChange(f),
    hot: () => hot,
    setHot: (next) => {
      if (next === hot) return;
      hot = next;
      hotListeners.notify();
    },
  };
};
