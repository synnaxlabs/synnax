// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  ethercat,
  type rack,
  status,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { Flux, Task } from "@synnaxlabs/pluto";
import { array, strings, TimeSpan, unique, verbs } from "@synnaxlabs/x";

import { findClash, retrieveHolders } from "@/feature/ethercat/device/identifier";
import { isConfigured, MAKE } from "@/feature/ethercat/device/types";
import { useRetrieveMultiple } from "@/feature/ethercat/slave/queries";
import { READ_TYPE, SCAN_TYPE, slavesOf, WRITE_TYPE } from "@/feature/ethercat/types";
import { Analytics } from "@/platform/analytics";
import { Device } from "@/platform/device";
import { identifierZ } from "@/platform/device/types";

export interface ToggleEnabledParams {
  keys: ethercat.slave.Key | ethercat.slave.Key[];
  enabled: boolean;
}

export const { useUpdate: useToggleEnabled } = Flux.createUpdate<ToggleEnabledParams>({
  name: "toggle enabled",
  verbs: verbs.UPDATE,
  update: async ({ data, client }) => {
    const set = ethercat.slave.set({ path: ["disabled"], value: !data.enabled });
    await Promise.all(
      array
        .toArray(data.keys)
        .map(async (key) => await client.ethercat.slaves.dispatch(key, set)),
    );
    return data;
  },
});

/** The scan task command that switches a slave to Synnax only. */
const SET_STANDALONE_COMMAND = "set_standalone";

const SWITCH: verbs.Verbs = {
  present: "switch",
  past: "switched",
  participle: "switching",
};

export interface SetStandaloneParams {
  slave: ethercat.slave.Slave;
}

export interface SetStandaloneResult extends SetStandaloneParams {
  /** The answer of the Driver to the switch, which says what the user does next. */
  answer: task.Status;
}

/**
 * How long a switch waits for the Driver. Writes to several slaves can be slow. It ends
 * before the default 60 s operation timeout of the Driver, whose error reply would read
 * as a refusal while the switch still runs.
 */
const SWITCH_TIMEOUT = TimeSpan.seconds(50);

const startTasks = async (tasks: task.Task[]): Promise<void> => {
  // A task that fails to start shows its own error.
  await Promise.allSettled(
    tasks.map(async (t) => await t.executeCommandSync({ type: "start" })),
  );
};

const isRunning = (t: task.Task): boolean =>
  (t.type === READ_TYPE || t.type === WRITE_TYPE) && t.status?.details.running === true;

/** @returns the tasks with a channel on a slave of the master. */
const onMaster = (
  tasks: task.Task[],
  slaves: ethercat.slave.Slave[],
  master: ethercat.master.Key,
): task.Task[] => {
  const keys = new Set(slaves.filter((s) => s.master === master).map((s) => s.key));
  return tasks.filter((t) => slavesOf(t.config).some((k) => keys.has(k)));
};

/**
 * Stops each EtherCAT read and write task that runs on the bus of the master. When a
 * stop fails, starts the tasks again.
 * @returns the stopped tasks.
 * @throws {Error} if a task fails to stop.
 */
const stopTasksOnMaster = async (
  client: Synnax,
  rack: rack.Key,
  master: ethercat.master.Key,
): Promise<task.Task[]> => {
  const running = (await client.tasks.retrieve({ rack, includeStatus: true })).filter(
    isRunning,
  );
  const keys = unique.unique(running.flatMap((t) => slavesOf(t.config)));
  const slaves = keys.length === 0 ? [] : await client.ethercat.slaves.retrieve(keys);
  const tasks = onMaster(running, slaves, master);
  let stopped = false;
  try {
    await Promise.all(
      tasks.map(async (t) => {
        const res = await t.executeCommandSync({ type: "stop" });
        if (res.variant === "error") throw status.toError(res);
      }),
    );
    stopped = true;
  } finally {
    if (!stopped) await startTasks(tasks);
  }
  return tasks;
};

/** The EtherCAT read and write tasks that run on the bus of the master, kept live. */
export const useRunningOnMaster = (
  rackKey: rack.Key,
  master: ethercat.master.Key,
): task.Task[] => {
  const tasks =
    Task.useResultMultiple({
      where: { rack: { eq: rackKey }, type: { in: [READ_TYPE, WRITE_TYPE] } },
    }).data ?? [];
  const running = tasks.filter(isRunning);
  const keys = unique.unique(running.flatMap((t) => slavesOf(t.config)));
  const slaves =
    useRetrieveMultiple(keys.length === 0 ? null : { where: { key: { in: keys } } })
      .data ?? [];
  return onMaster(running, slaves, master);
};

const RESTART: verbs.Verbs = {
  present: "restart",
  past: "restarted",
  participle: "restarting",
};

export interface RestartTasksParams {
  rack: rack.Key;
  master: ethercat.master.Key;
}

/**
 * Stops each EtherCAT read and write task that runs on the bus of the master, then
 * starts the tasks again, so that the bus starts with the saved settings of its
 * slaves. A task that fails to start shows its own error.
 * @throws {Error} if a task fails to stop, after the tasks start again.
 */
export const { useUpdate: useRestartTasks } = Flux.createUpdate<RestartTasksParams>({
  name: "tasks",
  verbs: RESTART,
  update: async ({ client, data }) => {
    await startTasks(await stopTasksOnMaster(client, data.rack, data.master));
    return data;
  },
});

/**
 * Stops each EtherCAT task that runs on the bus of the slave, then switches the
 * slave to Synnax only. When a stop fails or the Driver refuses the switch, starts the
 * tasks again. Else the tasks stay stopped, and the answer tells the user to start
 * them.
 */
export const { useUpdate: useSetStandalone } = Flux.createUpdate<
  SetStandaloneParams,
  SetStandaloneResult
>({
  name: "EtherCAT module",
  verbs: SWITCH,
  update: async ({ client, data }) => {
    const { rack, key, master } = data.slave;
    const scanTask = await client.tasks.retrieve({ type: SCAN_TYPE, rack, one: true });
    const tasks = await stopTasksOnMaster(client, rack, master);
    const res = await scanTask
      .executeCommandSync({
        type: SET_STANDALONE_COMMAND,
        args: { device: key },
        timeout: SWITCH_TIMEOUT,
      })
      .catch((e: unknown) => {
        const then =
          tasks.length === 0 ? "" : " Start your tasks again after you check it.";
        throw new Error(`The switch may still be running. Check the device.${then}`, {
          cause: e,
        });
      });
    if (res.variant === "error") {
      await startTasks(tasks);
      throw status.toError(res);
    }
    // The scan task writes each slave and its status at a scan. It also scans every
    // 5 s, so a failed scan command only delays them.
    await scanTask.executeCommand({ type: Device.SCAN_COMMAND }).catch(() => undefined);
    if (tasks.length === 0) return { ...data, answer: res };
    const description = `${res.description} Start your tasks again.`.trimStart();
    return { ...data, answer: { ...res, description } };
  },
});

/** The scan task command that turns off the DewesoftX filter. */
const DISABLE_DEWESOFT_FILTER_COMMAND = "disable_dewesoft_filter";

const TURN_OFF: verbs.Verbs = {
  present: "turn off",
  past: "turned off",
  participle: "turning off",
};

export interface DisableFilterParams {
  /** The scan task of the rack whose Driver turns off the filter. */
  scanner: task.Task;
}

/**
 * Starts to turn off the DewesoftX filter on the adapters that the last scan found it
 * blocks, and returns the answer of the Driver. Windows can ask for administrator
 * access on the computer that runs the Driver, and the next scans show whether the
 * filter is off.
 */
export const { useUpdate: useDisableFilter } = Flux.createUpdate<
  DisableFilterParams,
  task.Status
>({
  name: "the DewesoftX filter",
  verbs: TURN_OFF,
  update: async ({ data }) => {
    const res = await data.scanner.executeCommandSync({
      type: DISABLE_DEWESOFT_FILTER_COMMAND,
    });
    if (res.variant === "error") throw status.toError(res);
    return res;
  },
});

export interface ConfigureManyParams {
  keys: ethercat.slave.Key[];
}

interface ConfigureManyUpdateParams extends ConfigureManyParams {
  capture: Analytics.Sink["capture"];
}

const { useUpdate: useConfigureManyUpdate } =
  Flux.createUpdate<ConfigureManyUpdateParams>({
    name: "EtherCAT slaves",
    verbs: verbs.UPDATE,
    update: async ({ client, data }) => {
      for (const key of data.keys) {
        const slave = await client.ethercat.slaves.retrieve({ key });
        if (isConfigured(slave)) continue;
        // A fresh read sees the identifiers that earlier slaves of the loop took.
        const holders = await retrieveHolders(client);
        let identifier: string | undefined;
        for (const idea of strings.createShortIdentifiers(slave.name)) {
          for (let n = 1; identifier == null; n++) {
            const candidate = n === 1 ? idea : `${idea}_${n}`;
            if (!identifierZ.safeParse(candidate).success) break;
            if (findClash({ key, identifier: candidate }, holders) == null)
              identifier = candidate;
          }
          if (identifier != null) break;
        }
        if (identifier == null)
          throw new Error(
            `Synnax cannot suggest a free identifier for ${slave.name}. Configure the ` +
              "module by hand.",
          );
        await client.ethercat.slaves.dispatch(
          key,
          ethercat.slave.set({ path: ["identifier"], value: identifier }),
        );
        data.capture("device_configured", { make: MAKE });
      }
      return data;
    },
  });

/**
 * Gives each slave that is not configured the first identifier from its name that no
 * other device or slave holds, such as `iol` or `iol_2`.
 */
export const useConfigureMany = () => {
  const { capture } = Analytics.use();
  const { updateAsync } = useConfigureManyUpdate();
  return {
    updateAsync: async (params: ConfigureManyParams) =>
      await updateAsync({ ...params, capture }),
  };
};
