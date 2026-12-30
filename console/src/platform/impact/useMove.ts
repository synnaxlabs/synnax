// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { impact, type resource } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";

import { useDialog } from "@/platform/impact/Dialog";
import type { Tree } from "@/platform/tree";

/** A record as the tree shows it: its ID and name. */
export interface Named extends Pick<resource.Resource, "id" | "name"> {}

/** The inputs of a move into a group through the change dialog. */
export interface MoveParams {
  /** items are the channels and channel groups to move. */
  items: Named[];
  /**
   * into is the group that the items move into, then the records above it, nearest
   * first. The groups among them give the path that the dialog's title names. An empty
   * into moves the items out of every group.
   */
  into: Named[];
}

/**
 * Returns a function that moves channels and channel groups into a group through the
 * change dialog. The groups plan first, then the channels, and a cancel of the groups'
 * move cancels the channels' move too. Resolves true when an item moved.
 */
export const useMove = (): ((params: MoveParams) => Promise<boolean>) => {
  const plan = useDialog();
  return async ({ items, into }) => {
    const to = into.at(0)?.id.key;
    const path =
      to == null
        ? undefined
        : into
            .filter(({ id }) => id.type === "group")
            .map(({ name }) => name)
            .reverse()
            .join(".");
    const groups = items.filter(({ id }) => id.type === "group");
    const channels = items.filter(({ id }) => id.type === "channel");
    let moved = false;
    if (groups.length > 0) {
      const applied = await plan({
        change: impact.moveGroups(
          groups.map(({ id }) => id.key),
          to,
        ),
        names: groups.map(({ name }) => name),
        to: path,
      });
      if (applied == null) return false;
      moved = true;
    }
    if (channels.length > 0) {
      const applied = await plan({
        change: impact.moveChannels(
          channels.map(({ id }) => Number(id.key)),
          to,
        ),
        names: channels.map(({ name }) => name),
        to: path,
      });
      if (applied != null) moved = true;
    }
    return moved;
  };
};

/**
 * Returns a function that moves channels and channel groups to the top of a project or
 * of Global, in one change through the change dialog.
 */
export const useMoveToTier = (): ((items: Named[], to: Tree.Tier) => Promise<void>) => {
  const client = Synnax.use();
  const plan = useDialog();
  return async (items, to) => {
    if (client == null) return;
    const groups = items.filter(({ id }) => id.type === "group");
    const channels = items.filter(({ id }) => id.type === "channel");
    await plan({
      change: impact.moveToTier({
        groups: groups.map(({ id }) => id.key),
        channels: channels.map(({ id }) => Number(id.key)),
        project: to ?? undefined,
      }),
      names: [...groups, ...channels].map(({ name }) => name),
      to: to == null ? "Global" : (await client.projects.retrieve(to)).name,
    });
  };
};
