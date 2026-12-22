// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status, type Synnax, task } from "@synnaxlabs/client";

/**
 * Turns a scanner off or on, and waits until its Driver scans that way. The Driver takes
 * a saved config only on a start, so this saves the setting and starts the scanner. When
 * the start fails, it saves the old setting again, so the setting always says what the
 * scanner does.
 * @param scanner - The key of the scan task.
 * @throws if the Driver does not take the setting.
 */
export const setScanDisabled = async (
  client: Synnax,
  scanner: task.Key,
  disabled: boolean,
): Promise<void> => {
  const save = async (value: boolean): Promise<void> =>
    await client.tasks.dispatch(
      scanner,
      task.set({ path: ["config", "disabled"], value }),
    );
  await save(disabled);
  try {
    const reply = await client.tasks.executeCommandSync({
      task: scanner,
      type: "start",
      name: "the scanner",
    });
    if (reply.variant === "error") throw status.toError(reply);
  } catch (error) {
    try {
      await save(!disabled);
    } catch (cause) {
      throw new Error("The setting is saved, but the Driver did not take it.", {
        cause,
      });
    }
    throw error;
  }
};
