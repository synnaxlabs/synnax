// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, task } from "@synnaxlabs/client";
import { Flux, Task } from "@synnaxlabs/pluto";
import { errors, verbs } from "@synnaxlabs/x";

export interface SetParams {
  key: task.Key;
  dataSaving: boolean;
}

export const { useUpdate: useSet } = Flux.createUpdate<SetParams>({
  name: Task.RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, dataSaving } = data;
    const t = await client.tasks.retrieve({ key, includeStatus: true });
    const { config } = t.payload;
    // Only a task whose config has dataSavingDisabled, such as a read task, can change.
    if (!("dataSavingDisabled" in config)) return data;
    const dataSavingDisabled = !dataSaving;
    if (config.dataSavingDisabled === dataSavingDisabled) return data;
    const wasRunning = t.status?.details.running === true;
    const set = task.set({
      path: ["config", "dataSavingDisabled"],
      value: dataSavingDisabled,
    });
    await client.tasks.dispatch(key, set);
    if (!wasRunning) return data;
    try {
      await client.tasks.provision(key);
      await client.tasks.executeCommand({ task: key, type: "start" });
    } catch (e) {
      // The newer command applies the saved setting or stops the task.
      if (task.StartSupersededError.matches(e)) return data;
      // The path of a refusal names a field of the config, which no form shows here.
      throw PathError.matchExact(e) ? e.error : errors.fromUnknown(e);
    }
    return data;
  },
});
