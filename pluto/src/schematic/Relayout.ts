// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { type destructor, TimeSpan } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { use, useEffect } from "react";

import { Group } from "@/schematic/group";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { preprocess, useDispatch, useRead } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

/** WINDOW is how long after an edit a size that the canvas draws still moves parts. */
const WINDOW = TimeSpan.milliseconds(500);

/** Wait is an edit whose sizes the canvas still has to draw. */
interface Wait {
  tx: actions.Transaction<schematic.Action>;
  /** keys are the nodes that can draw at another size. */
  keys: Set<string>;
  /** undone is whether a change was there to redo before the edit. */
  undone: boolean;
  stop: destructor.Destructor;
  frame?: number;
  timer?: ReturnType<typeof setTimeout>;
}

/**
 * Relayout puts the parts of a group with a layout in their places after an edit of
 * this window changes the size of one, as a longer label does. The canvas must draw the
 * new size first, so the moves are an undo step of their own, except those of an add. A
 * live value never moves a part. Render it inside the diagram, in edit mode.
 */
export const Relayout = (): null => {
  const key = Scope.use();
  const client = Synnax.use();
  const read = useRead();
  const { beginTransaction } = useDispatch();
  const { nodesStore } = useReactFlowStoreApi();
  const keepout = use(Keepout.Context);
  const held = useSyncedRef(Node.GroupBox.Held.useMembers());

  useEffect(() => {
    if (client == null) return;
    const { schematics } = client;
    let wait: Wait | null = null;

    const end = (): actions.Transaction<schematic.Action> | null => {
      if (wait == null) return null;
      const { tx, stop, frame, timer } = wait;
      wait = null;
      stop();
      if (frame != null) cancelAnimationFrame(frame);
      clearTimeout(timer);
      return tx;
    };

    const place = (): void => {
      if (wait == null) return;
      wait.frame = undefined;
      const s = read();
      if (s == null || wait.tx.error?.() != null) return end()?.abort();
      // The drop of a drag lays its groups out itself.
      if (held.current.length > 0) return;
      const moves = s.nodes.flatMap(({ key, position }) =>
        wait?.keys.has(key) === true
          ? [schematic.setNodePosition({ key, position })]
          : [],
      );
      const actions = preprocess(s, moves);
      if (actions.length > 0) wait.tx.add(actions);
    };

    const schedule = (): void => {
      if (wait == null || wait.frame != null) return;
      wait.frame = requestAnimationFrame(place);
    };

    const handleEdit = (edit: schematic.Action[]): void => {
      const keys = Group.resizedBy(read()?.nodes ?? [], edit);
      if (keys.length === 0) return;
      if (wait == null) {
        const stops = [nodesStore.subscribe(schedule)];
        if (keepout != null) stops.push(keepout.subscribeExtents(schedule));
        wait = {
          tx: beginTransaction({ key }),
          keys: new Set(),
          undone: schematics.hasRedo(key),
          stop: () => stops.forEach((stop) => stop()),
        };
      }
      for (const k of keys) wait.keys.add(k);
      clearTimeout(wait.timer);
      wait.timer = setTimeout(() => void end()?.commit(), WINDOW.milliseconds);
      schedule();
    };

    const handleUndo = (): void => {
      if (wait == null) return;
      const undone = schematics.hasRedo(key);
      if (!undone || wait.undone) {
        wait.undone = undone;
        return;
      }
      // The undo writes the schematic only after this call, with the moves in it, so
      // the abort that takes them out comes next.
      const tx = end();
      queueMicrotask(() => tx?.abort());
    };

    const stops = [
      schematics.onEdit(handleEdit, key),
      schematics.onUndoStateChange(handleUndo, key),
    ];
    return () => {
      stops.forEach((stop) => stop());
      void end()?.commit();
    };
  }, [client, key, read, beginTransaction, nodesStore, keepout, held]);
  return null;
};
