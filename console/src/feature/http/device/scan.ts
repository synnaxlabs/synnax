// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, type rack, type Synnax, type task } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";
import * as z from "zod";

export const SCAN_TYPE = "http_scan";

/** The HTTP scanner for the task notification rule. A rack has a configured server once
 * it holds one. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.http.servers.retrieve({ where: { rack: { eq: rack } }, limit: 1 }))
      .length > 0,
};

/** Sends the request of a read endpoint once. Its reply holds the response's shape. */
export const SAMPLE_COMMAND_TYPE = "sample";

/** Sends the health check of a server that need not be saved, once. */
export const TEST_CONNECTION_COMMAND_TYPE = "test_connection";

export const SCAN_SCHEMAS = {
  type: z.literal(SCAN_TYPE),
  config: record.nullishToEmpty(),
  statusData: icd.shapesResponseZ.nullish(),
} as const satisfies task.Schemas;
