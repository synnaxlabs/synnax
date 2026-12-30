// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
import { DisconnectedError } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import { useKey } from "@/platform/task/useKey";

/**
 * @param type - The type of the command.
 * @param failure - The message of an error when the Driver refuses the command or does
 * not answer.
 * @param timeout - How long the Driver has for its answer.
 * @returns a function that sends the task the command with the given arguments, and
 * shows the error when it fails.
 */
export const useCommand = <Args extends object>(
  type: string,
  failure: string,
  timeout: TimeSpan,
): ((args: Args) => void) => {
  const client = Synnax.use();
  const key = useKey();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (args) => {
    if (client == null) throw new DisconnectedError();
    if (key == null) throw new Error("Task has not been configured");
    handleError(async () => {
      const { variant, name, message, description } =
        await client.tasks.executeCommandSync({
          task: key,
          type,
          args: { ...args },
          timeout,
          statusDataZ: z.unknown(),
        });
      if (variant === "error") addStatus({ variant, name, message, description });
    }, failure);
  };
};
