// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type logix,
  type rack,
  status,
  type Synnax,
  TimeSpan,
} from "@synnaxlabs/client";
import type { record } from "@synnaxlabs/x";

import { Device } from "@/platform/device";

const SCAN_TYPE = "logix_scan";

/**
 * The Logix scanner for the task notification rule. A rack has a configured controller
 * once it holds one.
 */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (
      await client.logix.controllers.retrieve({
        where: { rack: { eq: rack } },
        limit: 1,
      })
    ).length > 0,
};

/** Where the Driver of a rack reaches a controller. */
export interface ScanTarget extends Pick<
  logix.controller.Controller,
  "rack" | "address" | "path"
> {}

interface ScanCommand {
  type: string;
  timeout: TimeSpan;
  args?: record.Unknown;
}

/**
 * Has the Driver of the rack carry out a command on the controller.
 * @returns the data of the reply.
 * @throws the reason that the Driver gives when the command fails.
 */
export const executeScanCommand = async (
  client: Synnax,
  { rack, address, path }: ScanTarget,
  { type, timeout, args }: ScanCommand,
): Promise<unknown> => {
  const res = await Device.sendScanCommand(
    client,
    { type: SCAN_TYPE, rack },
    { type, timeout, args: { address, path, ...args } },
  );
  if (res.variant === "error") throw status.toError(res);
  return res.details?.data;
};

// The Driver of a rack handles one command at a time, so a test can wait 9 seconds
// for a browse.
const TEST_CONNECTION_TIMEOUT = TimeSpan.seconds(12);

/**
 * Asks the Driver of the rack to reach the controller.
 * @throws the reason that the Driver does not reach it.
 */
export const testConnection = async (
  client: Synnax,
  { rack, address, path }: ScanTarget,
): Promise<void> =>
  await Device.testConnection(
    client,
    { type: SCAN_TYPE, rack },
    { timeout: TEST_CONNECTION_TIMEOUT, args: { address, path } },
  );
