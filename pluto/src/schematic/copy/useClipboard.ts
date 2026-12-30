// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  type project,
  query,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Status } from "@synnaxlabs/lyra/status";
import { strings, xy } from "@synnaxlabs/x";
import type { ClipboardEvent, RefObject } from "react";

import {
  containerOf,
  type Items,
  place,
  type SelectionParams,
  take,
} from "@/schematic/copy/items";
import { Group } from "@/schematic/group";
import { useEdit, useRead, useSingleDispatch } from "@/schematic/queries";
import { Synnax } from "@/synnax";
import { Text } from "@/text";
import type { Diagram } from "@/vis/diagram";

// The "web " prefix is required: Chrome silently drops custom MIME types from
// the clipboard without it.
const MIME = "web application/synnax-schematic+json";
const VERSION = 2;

interface Payload extends Items {
  version: number;
  /** anchor is the mean position of the nodes, which a paste puts at the cursor. */
  anchor: xy.XY;
  /** configs is always empty, but a v0.62 Console cannot paste without it. */
  configs: Record<string, never>;
  /** looks holds what a paste draws for a text style that it cannot use. */
  looks?: Text.Looks;
}

const createPayload = (items: Items, looks: Text.Looks): Payload => {
  const { nodes } = items;
  const sum = nodes.reduce((at, n) => xy.translate(at, n.position), xy.ZERO);
  return {
    version: VERSION,
    ...items,
    configs: {},
    looks,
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

/**
 * @returns the items of the payload as the project can hold them. A text style that it
 * cannot use becomes its size and weight. A named color or a text style that nothing
 * knows, as in a copy from another Core, goes, and the item takes its default.
 * @throws {ZodError} if the config of an item is not valid.
 */
const fit = async (
  client: Client,
  { nodes, edges, looks }: Payload,
  project?: project.Key,
): Promise<Items> => {
  const pasteText = (ref: query.NamedRef) => Text.pasteRef(client, ref, project, looks);
  const keys = new Set<string>();
  query.mapNamed([nodes, edges], (ref) => {
    if (pasteText(ref) == null) keys.add(ref.key);
    return ref;
  });
  const held = new Set<string>();
  if (keys.size > 0) {
    const where = { key: { in: [...keys] } };
    const records = await Promise.all([
      client.colors.retrieve({ where }),
      client.textStyles.retrieve({ where }),
    ]);
    records.flat().forEach(({ key }) => held.add(key));
  }
  const fitted = query.mapNamed(
    { nodes, edges },
    (ref) => pasteText(ref) ?? (held.has(ref.key) ? ref : undefined),
  );
  return {
    nodes: fitted.nodes.map((n) => ({
      ...n,
      config: schematic.nodeConfigZ.parse(n.config),
    })),
    edges: fitted.edges.map((e) => ({
      ...e,
      config: schematic.edgeConfigZ.parse(e.config),
    })),
  };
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
  container,
}: UseClipboardParams): UseClipboardReturn => {
  const client = Synnax.use();
  const read = useRead();
  const edit = useEdit();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();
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
    const json = JSON.stringify(createPayload(items, Text.looksIn(client, items)));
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
    if (payload == null) return;
    e.preventDefault();
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot paste: no Core connected.");
      const items = await fit(client, payload, read()?.project);
      const { actions, keys } = place({
        items,
        offset: xy.sub(cursor, payload.anchor),
        parentOf: containerOf(read()?.nodes ?? [], sizeOf),
      });
      if (actions.length === 0) return;
      dispatch(actions);
      onSelect(keys);
    }, "Failed to paste");
  };

  return { onCopy, onCut, onPaste, ...triggers };
};
