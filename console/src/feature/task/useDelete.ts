// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, channel, type task } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Arc, type Flux, Synnax, Task } from "@synnaxlabs/pluto";
import { array, errors, unique } from "@synnaxlabs/x";
import pluralize from "pluralize";

import { ownedChannelsOf } from "@/feature/task/types";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const DELETE_CONCURRENCY = 8;

// The Core refuses a whole batch when a task or a channel uses one of its channels, so
// each channel goes in its own request. Returns the error of each channel that stayed.
const deleteEach = async (
  channels: channel.Client,
  keys: channel.Key[],
): Promise<Error[]> => {
  const queue = [...keys];
  const failures: Error[] = [];
  const work = async (): Promise<void> => {
    for (let key = queue.shift(); key != null; key = queue.shift())
      await channels
        .delete(key)
        .catch((e: unknown) => failures.push(errors.fromUnknown(e)));
  };
  await Promise.all(Array.from({ length: DELETE_CONCURRENCY }, work));
  return failures;
};

interface Owned {
  channels: channel.Key[];
  /** The indexes of the channels that the tasks do not own. */
  indexes: channel.Key[];
}

const retrieveOwned = async (
  channels: channel.Client | undefined,
  keys: channel.Key[],
): Promise<Owned> => {
  if (channels == null || keys.length === 0) return { channels: [], indexes: [] };
  const owned = await channels.retrieve({ where: { key: { in: keys } } });
  return {
    channels: owned.map(({ key }) => key),
    indexes: unique
      .unique(owned.map(({ index }) => index))
      .filter((key) => key !== 0 && !keys.includes(key)),
  };
};

const CHANNELS_DESCRIPTION =
  "Their recorded data is deleted too. A channel that another task uses stays. Arc " +
  "automations are not checked.";

/**
 * Returns a function that deletes tasks after a confirmation, which can also delete
 * the channels they created. The task of an Arc deletes the Arc.
 */
export const useDelete = (): ((tasks: task.Task[]) => void) => {
  const client = Synnax.use();
  const confirmDelete = Modals.useConfirmDelete({ type: "Task" });
  const canDeleteChannels = Access.useDeleteGranted(channel.TYPE_RESOURCE_ID);
  const dispatch = Session.useDispatch();
  const { update: deleteArcs } = Arc.useDelete({
    beforeUpdate: async ({ data }: Flux.BeforeUpdateParams<arc.Key | arc.Key[]>) => {
      dispatch(Session.Arc.remove({ keys: array.toArray(data) }));
      return data;
    },
  });
  const { updateAsync: deleteTasks } = Task.useDelete();
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  // The Core refuses to delete a channel that a task uses, and an index that a channel
  // uses, so the tasks go first, then the channels, then their indexes.
  return (tasks) => {
    const ownedKeys = canDeleteChannels
      ? unique.unique(tasks.flatMap(ownedChannelsOf))
      : [];
    handleError(
      async () => {
        const { channels, indexes } = await retrieveOwned(client?.channels, ownedKeys);
        const count = channels.length + indexes.length;
        let withChannels = false;
        if (count === 0) {
          if (!(await confirmDelete(tasks))) return;
        } else {
          const answer = await confirmDelete(tasks, {
            label: `Also delete the ${pluralize("channel", count, true)} ${
              tasks.length === 1 ? "it" : "they"
            } created`,
            description: CHANNELS_DESCRIPTION,
          });
          if (answer == null) return;
          withChannels = answer.option;
        }
        const arcKeys = tasks.map(arc.task.arcKeyOf).filter((key) => key != null);
        if (arcKeys.length > 0) deleteArcs(arcKeys);
        const taskKeys = tasks
          .filter(({ type }) => type !== arc.task.TYPE)
          .map(({ key }) => key);
        if (taskKeys.length === 0) return;
        if (!(await deleteTasks(taskKeys)) || !withChannels || client == null) return;
        const failures = [
          ...(await deleteEach(client.channels, channels)),
          ...(await deleteEach(client.channels, indexes)),
        ];
        if (failures.length > 0)
          addStatus({
            variant: "warning",
            message: `Kept ${pluralize("channel", failures.length, true)}`,
            description: failures.map(({ message }) => message).join("\n"),
          });
      },
      `Failed to delete ${pluralize("task", tasks.length)}`,
    );
  };
};
