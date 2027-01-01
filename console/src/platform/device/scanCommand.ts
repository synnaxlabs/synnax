// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  NotFoundError,
  rack as clientRack,
  status,
  type Synnax,
  type task,
  TimeSpan,
} from "@synnaxlabs/client";
import { errors, type record } from "@synnaxlabs/x";

import { Secret } from "@/platform/secret";

/** The scan task that a command goes to. */
export interface Scanner {
  /** The type of the scan task. */
  type: string;
  rack: clientRack.Key;
}

export interface ScanCommand {
  type: string;
  args: record.Unknown;
  /** How long to wait for the reply. */
  timeout: TimeSpan;
  /**
   * The secrets and certificates that the command reads. The rack reads them only
   * through a grant for this one command, which the command carries in place of args.
   */
  sources?: Secret.GrantSources;
}

const retrieveScanTask = async (
  client: Synnax,
  { type, rack }: Scanner,
): Promise<task.Task> => {
  try {
    return await client.tasks.retrieve({ type, rack, one: true });
  } catch (error) {
    if (!NotFoundError.matches(error)) throw errors.fromUnknown(error);
    throw new Error(
      "The Driver cannot do this yet. Restart it, or update it to the version of the Core.",
      { cause: error },
    );
  }
};

/**
 * Sends a command to the scan task of a rack and waits for its reply.
 * @returns the status of the reply, which can be a failure.
 * @throws {Error} if the rack has no such scan task, or if no reply comes in time.
 */
export const sendScanCommand = async (
  client: Synnax,
  scanner: Scanner,
  { type, args, timeout, sources = {} }: ScanCommand,
): Promise<task.Status> => {
  const scanTask = await retrieveScanTask(client, scanner);
  const items = await Secret.retrieveGrantItems(client, sources);
  if (items.secrets.length === 0 && items.certificates.length === 0)
    return await scanTask.executeCommandSync({ type, timeout, args });
  const grant = await client.secrets.grant({
    subject: clientRack.resourceID(scanner.rack),
    ...items,
    command: { task: scanTask.key, type, args },
  });
  return await scanTask.executeCommandSync({ type, timeout, args: { grant } });
};

/** The command that tries the connection to a device, which need not be stored. */
export const TEST_CONNECTION_COMMAND_TYPE = "test_connection";

/**
 * Has the scan task of a rack try the connection that args describe.
 * @throws {Error} with the reason that the connection fails.
 */
export const testConnection = async (
  client: Synnax,
  scanner: Scanner,
  command: Omit<ScanCommand, "type">,
): Promise<void> => {
  const res = await sendScanCommand(client, scanner, {
    type: TEST_CONNECTION_COMMAND_TYPE,
    ...command,
  });
  if (res.variant === "error") throw status.toError(res);
};

// The Driver tries such a connection for a few seconds at most, but its scan task runs
// one command at a time.
const TEST_DEVICE_TIMEOUT = TimeSpan.seconds(12);

/** The values of the connect form of a device. An empty key is a new device. */
interface FormDevice {
  key: string;
  rack: clientRack.Key;
  status?: unknown;
}

/**
 * Has the scan task of type, on the rack of device, try the connection to device. The
 * command holds the device in its device argument.
 * @param sources - The secrets and certificates that the connection sends.
 * @throws {Error} with the reason that the connection fails.
 */
export const testDevice = async (
  client: Synnax,
  type: string,
  { key, status: _, ...device }: FormDevice,
  sources?: Secret.GrantSources,
): Promise<void> => {
  // The key tells the Driver which open connection is of this device.
  const args = { device: key === "" ? device : { key, ...device } };
  const scanner = { type, rack: device.rack };
  await testConnection(client, scanner, {
    timeout: TEST_DEVICE_TIMEOUT,
    args,
    sources,
  });
};
