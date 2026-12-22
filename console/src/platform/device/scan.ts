// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, status, type Synnax, task } from "@synnaxlabs/client";

import { Rack } from "@/platform/rack";

const scanDisabledZ = task.scanConfigZ.pick({ disabled: true });

/**
 * @returns whether a scanner is off. While its Driver is there, the status of the
 * scanner says so. A Driver that is away can hold another setting than the saved one,
 * so then this reads the saved one.
 */
export const isScanDisabled = (
  r: rack.Payload | undefined,
  { config, status: stat }: task.Task,
): boolean => {
  if (r != null && Rack.isReady(r)) {
    if (stat?.details.running === true) return false;
    // A warning that a start was lost can cover the disabled status of the Driver.
    if (stat?.variant === "disabled" || stat?.variant === "warning") return true;
  }
  return scanDisabledZ.safeParse(config).data?.disabled === true;
};

/**
 * Turns a scanner off or on. The Driver takes a saved setting only on a start, so this
 * saves the setting and starts the scanner. When the Driver answers with an error, this
 * saves the opposite setting, which is what the scanner then does.
 * @returns a warning to show when the Driver did not answer. The setting stays saved.
 * @throws if the Driver answers with an error.
 */
export const setScanDisabled = async (
  client: Synnax,
  scanner: task.Key,
  disabled: boolean,
): Promise<status.Crude | null> => {
  const save = async (value: boolean): Promise<void> =>
    await client.tasks.dispatch(
      scanner,
      task.set({ path: ["config", "disabled"], value }),
    );
  await save(disabled);
  let reply: task.Status;
  try {
    reply = await client.tasks.executeCommandSync({
      task: scanner,
      type: "start",
      name: "the scanner",
    });
  } catch (error) {
    const message = "Setting saved, but the Driver did not take it";
    const { description } = status.fromException(error, message);
    return {
      variant: "warning",
      message,
      description: `The setting applies when the Driver starts again. If the Driver comes back without a restart, set it again. ${description}`,
    };
  }
  if (reply.variant !== "error") return null;
  try {
    await save(!disabled);
  } catch (error) {
    throw new Error(
      `The Driver did not take the setting, and it stays saved. ${reply.message}`,
      { cause: error },
    );
  }
  throw status.toError(reply);
};
