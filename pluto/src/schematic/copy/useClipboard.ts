// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type reference, schematic } from "@synnaxlabs/client";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Status } from "@synnaxlabs/lyra/status";
import { strings, xy } from "@synnaxlabs/x";
import type { ClipboardEvent, RefObject } from "react";
import * as z from "zod";

import { Clipboard } from "@/clipboard";
import {
  containerOf,
  type Items,
  place,
  type SelectionParams,
  take,
} from "@/schematic/copy/items";
import { Group } from "@/schematic/group";
import { useEdit, useInsert, useRead } from "@/schematic/queries";
import { Synnax } from "@/synnax";
import type { Diagram } from "@/vis/diagram";

const MIME = `${Clipboard.MIME_PREFIX}schematic+json`;
const VERSION = 2;

interface Payload extends Items, Partial<reference.Carried> {
  version: number;
  /** anchor is the mean position of the nodes, which a paste puts at the cursor. */
  anchor: xy.XY;
  /** configs is always empty, but a v0.62 Console cannot paste without it. */
  configs: Record<string, never>;
}

const itemsZ: z.ZodType<Items> = z.object({
  nodes: schematic.nodeZ.array(),
  edges: schematic.edgeZ.array(),
});

const createPayload = (items: Items, carried: reference.Carried): Payload => {
  const { nodes } = items;
  const sum = nodes.reduce((at, n) => xy.translate(at, n.position), xy.ZERO);
  return {
    version: VERSION,
    ...items,
    ...carried,
    configs: {},
    anchor: xy.scale(sum, 1 / Math.max(nodes.length, 1)),
  };
};

/** @returns the payload in the text, or null when the text holds none. */
const parsePayload = (raw: string): Payload | null => {
  try {
    const payload: Payload = JSON.parse(raw);
    return payload.version === VERSION ? payload : null;
  } catch {
    return null;
  }
};

export interface UseClipboardParams extends SelectionParams {
  /** container is the element that takes the copy, cut, and paste of a menu. */
  container?: RefObject<HTMLDivElement | null>;
}

export interface UseClipboardReturn extends Pick<
  clipboard.UseTriggersReturn,
  "copy" | "cut" | "paste"
> {
  onCopy: Diagram.ClipboardHandler;
  onCut: Diagram.ClipboardHandler;
  onPaste: Diagram.ClipboardHandler;
}

/**
 * useClipboard copies, cuts, and pastes symbols and lines through the clipboard. A cut
 * copies what a lock holds in place but leaves it on the schematic.
 */
export const useClipboard = ({
  selected,
  onSelect,
  sizeOf,
  boxOf,
  container,
}: UseClipboardParams): UseClipboardReturn => {
  const client = Synnax.use();
  const read = useRead();
  const edit = useEdit();
  const insert = useInsert();
  const handleError = Status.useErrorHandler();
  const fit = Clipboard.useFit();
  const { remember, isCutting, ...triggers } = clipboard.useTriggers({
    mime: MIME,
    container,
  });

  // Returns the keys it wrote, or null when it leaves the copy to the browser, as when
  // the person selects text.
  const write = (e: ClipboardEvent<HTMLDivElement>): string[] | null => {
    const s = read();
    if (client == null || s == null) return null;
    if ((window.getSelection()?.toString() ?? "") !== "") return null;
    const items = take(s, selected.current, "selected");
    const { nodes, edges } = items;
    if (nodes.length === 0 && edges.length === 0) return null;
    e.preventDefault();
    const json = JSON.stringify(
      createPayload(items, client.references.copy(itemsZ, items)),
    );
    const text = `${strings.count(nodes.length, "node")}, ${strings.count(edges.length, "edge")}`;
    e.clipboardData.setData(MIME, json);
    e.clipboardData.setData("text/plain", text);
    remember(json, text);
    return [...nodes, ...edges].map(({ key }) => key);
  };

  const onCut: Diagram.ClipboardHandler = (e) => {
    const keys = write(e);
    if (keys == null) return;
    edit((s) => Group.removeActions(s, keys));
    const removed = new Set(keys);
    onSelect(selected.current.filter((k) => !removed.has(k)));
  };

  // The browser fires a cut only in text, so the cut of a menu arrives as a copy.
  const onCopy: Diagram.ClipboardHandler = (e, cursor) => {
    if (isCutting()) onCut(e, cursor);
    else write(e);
  };

  const onPaste: Diagram.ClipboardHandler = (e, cursor) => {
    const payload = parsePayload(e.clipboardData.getData(MIME));
    const s = read();
    if (payload == null || s == null) return;
    e.preventDefault();
    handleError(async () => {
      const { nodes, edges, anchor, ...carried } = payload;
      const nodeKeys = nodes.map(({ key }) => key);
      const items = await fit({
        schema: itemsZ,
        // The warning must not name a channel of a line that place leaves behind.
        value: take({ nodes, edges }, nodeKeys, "between"),
        project: s.project,
        carried,
      });
      const { actions, keys } = place({
        items,
        offset: xy.sub(cursor, anchor),
        parentOf: containerOf(read()?.nodes ?? [], { sizeOf, boxOf }),
      });
      if (actions.length === 0) return;
      insert(actions);
      onSelect(keys);
    }, "Failed to paste");
  };

  return { onCopy, onCut, onPaste, ...triggers };
};
