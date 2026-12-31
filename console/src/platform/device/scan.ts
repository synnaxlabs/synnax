// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, status, type Synnax, task } from "@synnaxlabs/client";
import * as z from "zod";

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
    if (stat?.variant === "warning") return true;
    // The Core gives a task that was never deployed a disabled status with no hash.
    if (stat?.variant === "disabled" && stat.details.configHash !== "") return true;
  }
  return scanDisabledZ.safeParse(config).data?.disabled === true;
};

const NOT_READY = "Setting saved, but the Driver is not ready";
const NO_ANSWER = "Setting saved, but the Driver did not answer";
const ADVICE =
  "The Driver takes the setting when it starts. If it only lost its connection to the Core, set it again once it is back.";

const createWarning = (message: string, reason?: string): status.Crude => ({
  variant: "warning",
  message,
  description: [ADVICE, reason].filter(Boolean).join(" "),
});

/**
 * Turns a scanner of the rack r off or on. The Driver takes a saved setting only on a
 * start, so this saves the setting and starts the scanner. When the Driver answers with
 * an error, this saves the opposite setting, which is what the scanner then does.
 * @returns a warning to show when the Driver is away or did not answer. The setting
 * stays saved.
 * @throws if the Driver answers with an error.
 */
export const setScanDisabled = async (
  client: Synnax,
  r: rack.Payload,
  scanner: task.Key,
  disabled: boolean,
): Promise<status.Crude | null> => {
  const save = async (value: boolean): Promise<void> => {
    await client.tasks.dispatch(
      scanner,
      task.set({ path: ["config", "disabled"], value }),
    );
  };
  await save(disabled);
  if (!Rack.isReady(r)) return createWarning(NOT_READY, r.status?.description);
  // The start sends the cached config hash, which changes only on the Core's echo.
  await client.tasks.settled(scanner);
  let reply: task.Status<z.ZodUnknown>;
  try {
    reply = await client.tasks.executeCommandSync({
      task: scanner,
      type: "start",
      statusDataZ: z.unknown(),
    });
  } catch (error) {
    return createWarning(NO_ANSWER, status.fromException(error, NO_ANSWER).description);
  }
  if (reply.variant !== "error") return null;
  try {
    await save(!disabled);
  } catch (error) {
    const { description } = status.fromException(status.toError(reply), "");
    throw new Error(
      `The Driver did not take the setting, and it stays saved. ${description}`,
      { cause: error },
    );
  }
  throw status.toError(reply);
};
