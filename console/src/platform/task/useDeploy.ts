// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, task } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { errors } from "@synnaxlabs/x";

import { Panel } from "@/platform/panel";
import { useDeploys } from "@/platform/task/deploys";

const STILL_RUNS = "The task still runs its last deployed config.";

export interface DeployTaskParams {
  /** Deploys the task, and sends no start once the signal aborts. */
  deploy: (signal: AbortSignal) => Promise<void>;
  /** Reads the task as it is when the deploy fails. */
  read: () => Pick<task.Payload, "name" | "status" | "configHash">;
  /** What to do about a failure, for its toast. */
  hint?: string;
}

/**
 * Returns a function that runs a deploy of a task, unless one runs already. A failure
 * shows in the footer of the task form, so it toasts only when no focused window shows
 * the tab of the task.
 */
export const useDeploy = (): ((
  key: task.Key,
  params: DeployTaskParams,
) => Promise<void>) => {
  const deploys = useDeploys();
  const handleError = Status.useErrorHandler();
  const isShown = Panel.useGetIsShown();

  const toastUnlessShown = async (
    key: task.Key,
    exc: unknown,
    heading: Status.Heading,
  ): Promise<void> => {
    try {
      if (await isShown(task.resourceID(key))) return;
    } catch (check) {
      // The check only filters noise, so a failure whose check fails still toasts.
      console.error(`failed to check if task ${key} shows`, check);
    }
    handleError(exc, heading);
  };

  return async (key, { deploy, read, hint }) =>
    await deploys.run(key, {
      deploy: async (signal) => {
        try {
          await deploy(signal);
        } catch (e) {
          // The user replaced the start, for example with a stop, so nothing failed.
          if (!task.StartSupersededError.matches(e)) throw errors.fromUnknown(e);
        }
      },
      onError: (error) => {
        const { name, status: current, configHash } = read();
        const running = current?.details.running === true;
        const message = running ? "Failed to deploy changes" : "Failed to start task";
        void toastUnlessShown(key, error, { name, message, description: hint });
        return {
          error,
          status: status.fromException(error, {
            name,
            message,
            description: running ? STILL_RUNS : undefined,
          }),
          taskStatusTime: current?.time,
          configHash,
        };
      },
    });
};
