// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, query, type Synnax, task } from "@synnaxlabs/client";
import { Access, Synnax as PSynnax, Task } from "@synnaxlabs/pluto";

import { FORMS } from "@/feature/task/forms";
import { Analytics } from "@/platform/analytics";
import { Arc } from "@/platform/arc";
import { Task as PlatformTask } from "@/platform/task";
import { Session } from "@/session";

const START_HINT = "Open the task to check its configuration, then start it again.";
const REDEPLOY_HINT =
  "The task still runs its last deployed config. Open the task to check its " +
  "configuration, then redeploy it.";

// A user who cannot edit the task starts its stored config, as in the task form.
const canDeploy = (client: Synnax, { key, type }: task.Task): boolean =>
  type in FORMS && Access.updateGranted({ client, id: task.resourceID(key) });

/**
 * Returns a function that sends a command to tasks. A start of a task with changes that
 * no Driver runs yet deploys them first, as Start in the task form does. A start
 * reports the type of each task it started, or a deploy for the task of an Arc.
 */
export const useCommand = (): ((
  tasks: task.Task[],
  command: PlatformTask.Command,
) => void) => {
  const client = PSynnax.use();
  const openProject = Session.Project.useSelectOptionalSelected();
  const deploys = PlatformTask.useDeploys();
  const runDeploy = PlatformTask.useDeploy();
  const confirmDeploy = PlatformTask.useConfirmDeploy();
  const { capture } = Analytics.use();
  const { updateAsync: runCommand } = Task.useCommand();
  const captureDeploy = Arc.useCaptureDeploy();
  const { update: runArcCommand } = Task.useCommand({ afterSuccess: captureDeploy });

  const confirmStored = async (
    client: Synnax,
    tasks: task.Task[],
  ): Promise<task.ProvisionOptions | null> => {
    const keys = tasks.map(({ key }) => key);
    // An open form can hold an edit that the Core has not stored yet.
    await Promise.all(keys.map(async (key) => await client.tasks.settled(key)));
    return await confirmDeploy(client, keys, { takes: true });
  };

  const deploy = async (
    client: Synnax,
    { key, type, payload }: task.Task,
    confirmed: Promise<task.ProvisionOptions | null>,
    turn: Promise<void>,
  ): Promise<void> =>
    await runDeploy(key, {
      deploy: async (signal) => {
        await turn;
        const options = await confirmed;
        if (options == null || signal.aborted) return;
        const form = await FORMS[type].load();
        if (await form.deploy({ client, key, signal, openProject, options }))
          capture("task_started", { type });
      },
      read: () => {
        const cached = client.tasks.watch(key).getCached();
        return query.isLive(cached) ? cached.payload : payload;
      },
      hint: payload.status?.details.running === true ? REDEPLOY_HINT : START_HINT,
    });

  return (tasks, command) => {
    const commandsOf = (targets: task.Task[]) =>
      targets.map(({ key }) => ({ task: key, type: command }));
    const arcTasks = tasks.filter(({ type }) => type === arc.task.TYPE);
    let otherTasks = tasks.filter(({ type }) => type !== arc.task.TYPE);
    if (command === "stop") for (const { key } of otherTasks) deploys.cancel(key);
    else if (client != null) {
      const undeployed = otherTasks.filter(
        (t) => PlatformTask.undeployed(t.payload) && canDeploy(client, t),
      );
      otherTasks = otherTasks.filter((t) => !undeployed.includes(t));
      // A deploy that runs already asks on its own.
      const toDeploy = undeployed.filter(({ key }) => !deploys.isActive(key));
      if (toDeploy.length > 0) {
        const confirmed = confirmStored(client, toDeploy);
        // Each deploy can create channels, and two of them could want one name, so one
        // deploy runs at a time.
        void toDeploy.reduce(
          async (turn, t) => await deploy(client, t, confirmed, turn),
          Promise.resolve(),
        );
      }
    }
    if (otherTasks.length > 0)
      void runCommand(commandsOf(otherTasks)).then((ran) => {
        if (ran && command === "start")
          for (const { type } of otherTasks) capture("task_started", { type });
      });
    if (arcTasks.length > 0) runArcCommand(commandsOf(arcTasks));
  };
};
