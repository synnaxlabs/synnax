// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { type destructor, patch, TimeSpan } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { use, useEffect } from "react";

import { Group } from "@/schematic/group";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { preprocess, useDispatch, useRead } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

/** WINDOW is how long after an edit a size that the canvas draws can move parts. */
const WINDOW = TimeSpan.milliseconds(500);

/**
 * QUIET is how long the parts rest before a wait ends ahead of its window, so that the
 * next edit is an undo step of its own.
 */
const QUIET = TimeSpan.milliseconds(100);

/** Wait is an edit whose sizes the canvas still has to draw. */
interface Wait {
  tx: actions.Transaction<schematic.Action>;
  /** keys are the nodes that can draw at another size. */
  keys: Set<string>;
  /** typing is whether the edit goes on with the last one, as typing a name does. The
   * moves then come after all of it, since they would split its undo step. */
  typing: boolean;
  /** undone is whether a change was there to redo before the edit. */
  undone: boolean;
  /** over is whether the next frame is the last. */
  over: boolean;
  stop: destructor.Destructor;
  frame?: number;
  limit?: ReturnType<typeof setTimeout>;
  quiet?: ReturnType<typeof setTimeout>;
}

// fieldsOf names the fields that an edit sets. It is empty for an edit that sets none,
// as one that adds a node.
const fieldsOf = (edit: schematic.Action[]): string =>
  edit
    .flatMap((a) => (a.type === "set" || a.type === "remove" ? patch.pathOf(a) : []))
    .join("/");

/**
 * Relayout puts the parts of a group with a layout in their places after an edit of
 * this window changes the size of one, as a longer label does. The canvas must draw the
 * new size first, so the moves are an undo step of their own, except those of an add.
 * An undo that comes before that step exists takes the moves back with the edit, and a
 * redo of the edit makes them again. After such a redo, the moves of an add are an undo
 * step of their own too. A live value never moves a part. Render it inside the diagram,
 * in edit mode.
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
    let lastFields = "";
    // The nodes of the wait that an undo ended, until a redo or the next edit.
    let undoneKeys: Iterable<string> | null = null;

    const end = (): actions.Transaction<schematic.Action> | null => {
      if (wait == null) return null;
      const { tx, stop, frame, limit, quiet } = wait;
      wait = null;
      stop();
      if (frame != null) cancelAnimationFrame(frame);
      clearTimeout(limit);
      clearTimeout(quiet);
      return tx;
    };

    const place = (): void => {
      if (wait == null) return;
      wait.frame = undefined;
      const s = read();
      if (s == null || wait.tx.error?.() != null) return end()?.abort();
      // The drop of a drag lays its groups out itself.
      const moves = s.nodes.flatMap(({ key, position }) =>
        held.current.length === 0 && wait?.keys.has(key) === true
          ? [schematic.setNodePosition({ key, position })]
          : [],
      );
      const actions = preprocess(s, moves);
      if (actions.length > 0) wait.tx.add(actions);
      if (wait.over) return void end()?.commit();
      if (wait.typing || (actions.length === 0 && wait.quiet != null)) return;
      clearTimeout(wait.quiet);
      wait.quiet = setTimeout(finish, QUIET.milliseconds);
    };

    const schedule = (): void => {
      if (wait == null || wait.frame != null) return;
      wait.frame = requestAnimationFrame(place);
    };

    // The last edit can still be undrawn, so the wait ends with a frame.
    const finish = (): void => {
      if (wait != null) wait.over = true;
      schedule();
    };

    const start = (keys: Iterable<string>, typing = false): void => {
      if (wait == null) {
        const stops = [nodesStore.subscribe(schedule)];
        if (keepout != null) stops.push(keepout.subscribeExtents(schedule));
        wait = {
          tx: beginTransaction({ key }),
          keys: new Set(),
          typing,
          undone: schematics.hasRedo(key),
          over: false,
          stop: () => stops.forEach((stop) => stop()),
        };
      }
      for (const k of keys) wait.keys.add(k);
      if (wait.limit == null || (typing && wait.typing)) {
        clearTimeout(wait.limit);
        wait.limit = setTimeout(finish, WINDOW.milliseconds);
      }
      schedule();
    };

    const handleEdit = (edit: schematic.Action[]): void => {
      undoneKeys = null;
      const keys = Group.resizedBy(read()?.nodes ?? [], edit);
      if (keys.length === 0) return;
      const fields = fieldsOf(edit);
      start(keys, fields !== "" && fields === lastFields);
      lastFields = fields;
    };

    // A redo and an edit both end what there is to redo, and only the edit then calls
    // handleEdit.
    const handleRedo = (): void => {
      if (undoneKeys == null || read() == null) return;
      start(undoneKeys);
      undoneKeys = null;
    };

    const handleUndoState = (): void => {
      const undone = schematics.hasRedo(key);
      if (wait == null) {
        if (!undone) queueMicrotask(handleRedo);
      } else if (!undone || wait.undone) wait.undone = undone;
      else {
        undoneKeys = wait.keys;
        // The undo writes the schematic only after this call, with the moves in it, so
        // the abort that takes them out comes next.
        const tx = end();
        queueMicrotask(() => tx?.abort());
      }
    };

    const stops = [
      schematics.onEdit(handleEdit, key),
      schematics.onUndoStateChange(handleUndoState, key),
    ];
    return () => {
      stops.forEach((stop) => stop());
      void end()?.commit();
    };
  }, [client, key, read, beginTransaction, nodesStore, keepout, held]);
  return null;
};
