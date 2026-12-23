// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DisconnectedError,
  query,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid, xy } from "@synnaxlabs/x";

import { Drop } from "@/schematic/drop";
import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

// The space, in diagram pixels, between the tops of the symbols in a column.
const STEP = 90;

const specOf = async (
  client: Client,
  config: Node.Config,
): Promise<schematic.symbol.Spec | undefined> => {
  if (config.variant !== "symbol") return undefined;
  switch (config.spec.type) {
    case "builtin":
      return Node.BUILTINS.get(config.spec.name);
    case "custom":
      return (await client.schematics.symbols.retrieve({ key: config.spec.key })).data;
    case "missing":
      return undefined;
  }
};

export interface UseDropChannelsParams {
  /** Called with the keys of the symbols that a drop makes or binds. */
  onSelectionChange?: (keys: string[]) => void;
}

/**
 * DropChannels drops the channels with the given keys on the schematic. On a symbol
 * that they fit, they bind it. Elsewhere, they make the symbols that
 * {@link Drop.symbolsOf} gives, in a column whose top left corner is at position. Each
 * symbol joins the container whose wall holds its top left corner. The drop is one undo
 * step, and it selects what it made or bound.
 * @param target - The key of the node under the pointer, if any.
 */
export type DropChannels = (
  keys: channel.Key[],
  position: xy.XY,
  target?: string,
) => void;

/** @returns a function that drops channels on the schematic in scope. */
export const useDropChannels = ({
  onSelectionChange,
}: UseDropChannelsParams): DropChannels => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();

  const bindTarget = async (
    c: Client,
    target: string,
    channels: Drop.Channel[],
  ): Promise<boolean> => {
    const s = c.schematics.watch({ key }).getCached();
    const base = query.isLive(s)
      ? s.nodes.find((n) => n.key === target)?.config
      : undefined;
    if (base == null || !Node.isConfig(base)) return false;
    const next = Drop.fill(base, channels, await specOf(c, base));
    if (next == null) return false;
    dispatch(schematic.setChanged({ key: target, base, next }));
    onSelectionChange?.([target]);
    return true;
  };

  return (keys, position, target) =>
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot drop channels: no Core connected.");
      const retrieved = new Map(
        (await client.channels.retrieve(keys)).map((ch) => [ch.key, ch]),
      );
      const channels = keys.flatMap((k) => retrieved.get(k) ?? []);
      if (target != null && (await bindTarget(client, target, channels))) return;
      const s = client.schematics.watch({ key }).getCached();
      const held = query.isLive(s) ? s.nodes : [];
      const nodes = Drop.symbolsOf(channels).map((symbol, i) => {
        const at = xy.translate(position, { x: 0, y: i * STEP });
        const node = { ...symbol, key: uuid.create(), position: at };
        const parent = Group.containerAt(held, at);
        return parent == null ? node : { ...node, parent };
      });
      if (nodes.length === 0) return;
      dispatch(nodes.map((node) => schematic.setNode({ node })));
      onSelectionChange?.(nodes.map((n) => n.key));
    }, "Failed to drop channels");
};
