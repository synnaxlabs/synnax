// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type task } from "@synnaxlabs/client";
import { Task } from "@synnaxlabs/pluto";

import { Analytics } from "@/platform/analytics";
import { Arc as PlatformArc } from "@/platform/arc";
import type { Task as PlatformTask } from "@/platform/task";

/**
 * Returns a function that sends a command to tasks. A start reports the type of each
 * task it started, or a deploy for the task of an Arc.
 */
export const useCommand = (): ((
  tasks: task.Task[],
  command: PlatformTask.Command,
) => void) => {
  const { capture } = Analytics.use();
  const { updateAsync: runCommand } = Task.useCommand();
  const captureDeploy = PlatformArc.useCaptureDeploy();
  const { update: runArcCommand } = Task.useCommand({ afterSuccess: captureDeploy });
  return (tasks, command) => {
    const commandsOf = (targets: task.Task[]) =>
      targets.map(({ key }) => ({ task: key, type: command }));
    const arcTasks = tasks.filter(({ type }) => type === arc.task.TYPE);
    const otherTasks = tasks.filter(({ type }) => type !== arc.task.TYPE);
    if (otherTasks.length > 0)
      void runCommand(commandsOf(otherTasks)).then((ran) => {
        if (ran && command === "start")
          otherTasks.forEach(({ type }) => capture("task_started", { type }));
      });
    if (arcTasks.length > 0) runArcCommand(commandsOf(arcTasks));
  };
};
