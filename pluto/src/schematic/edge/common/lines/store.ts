// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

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
}

/** Connection is a line a person drags out of a handle before they let go. */
export interface Connection {
  source: End;
  /** param is the key of the handle the line leaves. */
  param: string;
  /** cursor is where the pointer is, in schematic space. */
  cursor: xy.XY;
  /** target is the handle under the cursor, with its key. */
  target: (End & { param: string }) | null;
}

/**
 * Store holds the drawn lines of a schematic, and the inputs that change them while a
 * person draws: the draft line and the paths being dragged.
 */
export interface Store {
  /** subscribe notifies when a line changes. */
  subscribe: (onChange: () => void) => () => void;
  get: () => Line[];
  line: (key: string) => Line | undefined;
  /** meet returns where the lines at a junction meet, from its center. */
  meet: (key: string) => xy.XY | undefined;
  /** commit swaps in new lines, and where they meet at each junction. Lines that did
   * not change keep their identity. */
  commit: (next: Line[], meets?: Map<string, xy.XY>) => void;
  /** subscribeInput notifies when the draft or a dragged path changes. */
  subscribeInput: (onChange: () => void) => () => void;
  draft: () => Draft | null;
  setDraft: (draft: Draft | null) => void;
  /** subscribeGuides notifies when the snap guides change. */
  subscribeGuides: (onChange: () => void) => () => void;
  /** guides show what the cursor snapped to while a person draws or slides a line. */
  guides: () => Pen.Guide[];
  setGuides: (guides: Pen.Guide[]) => void;
  /** subscribeConnection notifies when a dragged connection moves or ends. */
  subscribeConnection: (onChange: () => void) => () => void;
  connection: () => Connection | null;
  setConnection: (connection: Connection | null) => void;
  /** dragged returns the corners a person is dragging a line onto. */
  dragged: (key: string) => xy.XY[] | undefined;
  drag: (key: string, bends: xy.XY[]) => void;
  /** slid returns where a person is sliding the label copies of a line to. */
  slid: (key: string) => schematic.EdgeLabelPosition[] | undefined;
  slide: (key: string, positions: schematic.EdgeLabelPosition[]) => void;
  /** release drops the dragged path and the slid labels of a line. */
  release: (key: string) => void;
}

export const createStore = (): Store => {
  let lines: Line[] = [];
  let byKey = new Map<string, { signature: string; line: Line }>();
  let meets = new Map<string, xy.XY>();
  let meetsSignature = "[]";
  let draft: Draft | null = null;
  let draftSignature = "null";
  let connection: Connection | null = null;
  let guides: Pen.Guide[] = [];
  let guidesSignature = "[]";
  const guideListeners = new Set<() => void>();
  const dragged = new Map<string, xy.XY[]>();
  const slid = new Map<string, schematic.EdgeLabelPosition[]>();
  const outputs = new Set<() => void>();
  const inputs = new Set<() => void>();
  const connections = new Set<() => void>();
  const listen = (set: Set<() => void>, f: () => void): (() => void) => {
    set.add(f);
    return () => set.delete(f);
  };
  const notify = (set: Set<() => void>): void => set.forEach((f) => f());
  return {
    subscribe: (f) => listen(outputs, f),
    get: () => lines,
    line: (key) => byKey.get(key)?.line,
    meet: (key) => meets.get(key),
    commit: (next, nextMeets = new Map()) => {
      const moved = JSON.stringify([...nextMeets]);
      let changed = next.length !== lines.length || moved !== meetsSignature;
      if (moved !== meetsSignature) {
        // A junction whose meet stays keeps the same point, so its grip draws again
        // only when it moves.
        const prevMeets = meets;
        meets = new Map(
          [...nextMeets].map(([key, at]) => {
            const prev = prevMeets.get(key);
            return [key, prev != null && xy.equals(prev, at) ? prev : at];
          }),
        );
        meetsSignature = moved;
      }
      const nextByKey = new Map<string, { signature: string; line: Line }>();
      const nextLines = next.map((line, i) => {
        const signature = JSON.stringify(line);
        const prev = byKey.get(line.key);
        const kept = prev?.signature === signature ? prev.line : line;
        if (kept !== lines[i]) changed = true;
        nextByKey.set(line.key, { signature, line: kept });
        return kept;
      });
      if (!changed) return;
      lines = nextLines;
      byKey = nextByKey;
      notify(outputs);
    },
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
    subscribeConnection: (f) => listen(connections, f),
    connection: () => connection,
    setConnection: (next) => {
      connection = next;
      notify(connections);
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
  };
};
