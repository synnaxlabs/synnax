// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, type Synnax, task } from "@synnaxlabs/client";
import { Flux, Task } from "@synnaxlabs/pluto";
import { errors, strings, verbs } from "@synnaxlabs/x";

import { Task as PlatformTask } from "@/platform/task";

export interface SetParams {
  keys: task.Key[];
  dataSaving: boolean;
}

interface UpdateParams extends SetParams {
  /** Asks before a deploy that changes what others use. A no resolves to null. */
  confirmDeploy: ReturnType<typeof PlatformTask.useConfirmDeploy>;
}

/** @returns whether the task runs, so that only a restart applies the setting. */
const save = async (
  client: Synnax,
  key: task.Key,
  dataSaving: boolean,
): Promise<boolean> => {
  const t = await client.tasks.retrieve({ key, includeStatus: true });
  const { config } = t.payload;
  // Only a task whose config has dataSavingDisabled, such as a read task, can change.
  if (!("dataSavingDisabled" in config)) return false;
  const dataSavingDisabled = !dataSaving;
  if (config.dataSavingDisabled === dataSavingDisabled) return false;
  const path = ["config", "dataSavingDisabled"];
  await client.tasks.dispatch(key, task.set({ path, value: dataSavingDisabled }));
  return t.status?.details.running === true;
};

const restart = async (
  client: Synnax,
  key: task.Key,
  options: task.ProvisionOptions,
): Promise<void> => {
  try {
    await client.tasks.provision(key, [], options);
    await client.tasks.executeCommand({ task: key, type: "start" });
  } catch (e) {
    // The newer command applies the saved setting or stops the task.
    if (task.StartSupersededError.matches(e)) return;
    // The path of a refusal names a field of the config, which no form shows here.
    throw PathError.matchExact(e) ? e.error : errors.fromUnknown(e);
  }
};

const throwFailures = (results: PromiseSettledResult<unknown>[]): void => {
  const failures = results
    .filter((r) => r.status === "rejected")
    .map(({ reason }) => errors.fromUnknown(reason));
  if (failures.length === 1) throw failures[0];
  if (failures.length > 1)
    throw new AggregateError(
      failures,
      failures.map((e) => strings.completeSentence(e.message)).join(" "),
    );
};

const { useUpdate } = Flux.createUpdate<UpdateParams>({
  name: Task.RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { keys, dataSaving, confirmDeploy } = data;
    const saves = await Promise.allSettled(
      keys.map(async (key) => await save(client, key, dataSaving)),
    );
    const running = keys.filter((_, i) => {
      const saved = saves[i];
      return saved.status === "fulfilled" && saved.value;
    });
    // The check reads the stored configs, so it comes after the saves.
    const options = running.length > 0 ? await confirmDeploy(client, running) : null;
    const results =
      options == null
        ? []
        : await Promise.allSettled(
            (await PlatformTask.retrieveRunning(client, running)).map(
              async (key) => await restart(client, key, options),
            ),
          );
    throwFailures([...saves, ...results]);
    return data;
  },
});

/**
 * Returns a function that turns data saving on or off for tasks, then restarts the ones
 * that run. It first asks once when the restarts change what others use, and a no
 * leaves the setting saved. It resolves to false when a task fails.
 */
export const useSet = (): ((params: SetParams) => Promise<boolean>) => {
  const confirmDeploy = PlatformTask.useConfirmDeploy();
  const { updateAsync } = useUpdate();
  return async (params) => await updateAsync({ ...params, confirmDeploy });
};
