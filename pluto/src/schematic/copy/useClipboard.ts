// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  color,
  DisconnectedError,
  schematic,
  type Synnax as Client,
  ValidationError,
} from "@synnaxlabs/client";
import { clipboard } from "@synnaxlabs/lyra/clipboard";
import { Status } from "@synnaxlabs/lyra/status";
import { type record, strings, xy } from "@synnaxlabs/x";
import type { ClipboardEvent, RefObject } from "react";

import {
  containerOf,
  type Items,
  place,
  type SelectionParams,
  take,
} from "@/schematic/copy/items";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { useEdit, useRead, useSingleDispatch } from "@/schematic/queries";
import { Synnax } from "@/synnax";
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
  /** core is the Core that the copy comes from. */
  core?: { key: string; name: string };
}

const coreOf = (client: Client | null): Payload["core"] => {
  const key = client?.connection.status.details.clusterKey ?? "";
  return key === "" ? undefined : { key, name: client?.params.name ?? "another Core" };
};

const usesChannels = ({ nodes }: Items): boolean =>
  nodes.some(({ config }) =>
    [...Node.channelsOf(config), ...Node.commandChannelsOf(config)].some(
      (key) => key !== 0,
    ),
  );

const createPayload = (items: Items, core: Payload["core"]): Payload => {
  const { nodes } = items;
  const sum = nodes.reduce((at, n) => xy.translate(at, n.position), xy.ZERO);
  return {
    version: VERSION,
    ...items,
    configs: {},
    core,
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

const namedKey = (value: unknown): color.Key | null => {
  const ref = color.namedRefZ.safeParse(value);
  return ref.success ? ref.data.key : null;
};

/**
 * @returns the items without each named color that the Core does not hold, as when they
 * come from another Core. A symbol paints its fallback in its place.
 * @throws {ZodError} if the config of an item is not valid.
 */
const dropMissingColors = async (
  client: Client,
  { nodes, edges }: Items,
): Promise<Items> => {
  const keys = [...nodes, ...edges].flatMap(({ config }) =>
    Object.values(config).flatMap((v) => namedKey(v) ?? []),
  );
  const held = new Set(
    keys.length === 0
      ? []
      : (await client.colors.retrieve({ where: { key: { in: keys } } })).map(
          (c) => c.key,
        ),
  );
  const drop = (config: record.Unknown): record.Unknown =>
    Object.fromEntries(
      Object.entries(config).filter(([, v]) => {
        const key = namedKey(v);
        return key == null || held.has(key);
      }),
    );
  return {
    nodes: nodes.map((n) => ({
      ...n,
      config: schematic.nodeConfigZ.parse(drop(n.config)),
    })),
    edges: edges.map((e) => ({
      ...e,
      config: schematic.edgeConfigZ.parse(drop(e.config)),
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
    if (s == null || (window.getSelection()?.toString() ?? "") !== "") return null;
    const items = take(s, selected.current ?? [], "selected");
    const { nodes, edges } = items;
    if (nodes.length === 0 && edges.length === 0) return null;
    e.preventDefault();
    const json = JSON.stringify(createPayload(items, coreOf(client)));
    e.clipboardData.setData(MIME, json);
    e.clipboardData.setData(
      "text/plain",
      `${strings.count(nodes.length, "node")}, ${strings.count(edges.length, "edge")}`,
    );
    remember(json);
    return [...nodes, ...edges].map(({ key }) => key);
  };

  const remove = (keys: string[]) => {
    edit((s) => Group.removeActions(s, keys));
    const removed = new Set(keys);
    onSelect((selected.current ?? []).filter((k) => !removed.has(k)));
  };

  const onCut: Diagram.ClipboardHandler = (e) => {
    const keys = write(e);
    if (keys != null) remove(keys);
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
      // A channel key means a different channel on another Core.
      const [from, to] = [payload.core, coreOf(client)];
      if (from != null && to != null && from.key !== to.key && usesChannels(payload))
        throw new ValidationError(
          `The symbols use channels of ${from.name}. A schematic on ${to.name} can ` +
            `only use channels of ${to.name}.`,
        );
      const items = await dropMissingColors(client, payload);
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
