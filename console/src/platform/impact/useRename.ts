// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, impact, query, type resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";

import { type DialogParams, useDialog } from "@/platform/impact/Dialog";

/** A rename through the change dialog, in the form of an update hook. */
export interface UseRenameReturn<K extends record.Key> {
  update: (params: record.KeyedNamed<K>) => void;
  /** Resolves true when the rename applied, and false on a cancel or a failure. */
  updateAsync: (
    params: record.KeyedNamed<K>,
    options?: Pick<DialogParams, "beforeApply">,
  ) => Promise<boolean>;
}

/**
 * Renames a channel through the change dialog, which applies the rename at once when it
 * changes no other record. A handle that comes from the name follows it. When another
 * record has the new handle, a status says that the handle stays.
 */
export const useRenameChannel = (): UseRenameReturn<channel.Key> => {
  const client = Synnax.use();
  const plan = useDialog();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  const holderOf = async (holder?: resource.ID): Promise<string | undefined> => {
    if (client == null || holder == null) return undefined;
    return (await client.resources.retrieve([holder])).at(0)?.name;
  };

  const updateAsync: UseRenameReturn<channel.Key>["updateAsync"] = async (
    { key, name },
    options,
  ) => {
    if (client == null) return false;
    const cached = client.channels.watch(key).getCached();
    const ch = query.isLive(cached) ? cached : await client.channels.retrieve(key);
    const { handle } = ch;
    const applied = await plan({
      change: impact.editChannel(key, { name }),
      names: [channel.displayName(ch)],
      ...options,
    });
    if (applied == null) return false;
    const { follow } = applied;
    if (follow?.stays === true) {
      const holder = await holderOf(follow.holder);
      addStatus({
        variant: "info",
        name,
        message: `The handle stays ${handle}`,
        description:
          holder == null
            ? `The handle ${follow.handle} is not free.`
            : `"${holder}" has the handle ${follow.handle}.`,
      });
    }
    return true;
  };
  return {
    update: (params) =>
      handleError(async () => {
        await updateAsync(params);
      }, "Failed to rename channel"),
    updateAsync,
  };
};

/**
 * Renames a channel folder through the change dialog, as {@link useRenameChannel}
 * renames a channel. A folder whose new handle is taken gets a number after it.
 */
export const useRenameGroup = (): Pick<UseRenameReturn<string>, "updateAsync"> => {
  const client = Synnax.use();
  const plan = useDialog();
  return {
    updateAsync: async ({ key, name }) => {
      if (client == null) return false;
      const { name: current } = await client.groups.retrieve({ key });
      const change = impact.editGroup(key, { name });
      return (await plan({ change, names: [current] })) != null;
    },
  };
};
