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

const TEST_CONNECTION_COMMAND_TYPE = "test_connection";

const TEST_CONNECTION_TIMEOUT = TimeSpan.seconds(10);

/**
 * Asks the Driver of the rack to reach the controller.
 * @throws the reason that the Driver does not reach it.
 */
export const testConnection = async (
  client: Synnax,
  {
    rack,
    address,
    path,
  }: Pick<logix.controller.Controller, "rack" | "address" | "path">,
): Promise<void> => {
  const scanTask = await client.tasks.retrieve({ type: SCAN_TYPE, rack, one: true });
  const res = await scanTask.executeCommandSync({
    type: TEST_CONNECTION_COMMAND_TYPE,
    timeout: TEST_CONNECTION_TIMEOUT,
    args: { address, path },
  });
  if (res.variant === "error") throw status.toError(res);
};
