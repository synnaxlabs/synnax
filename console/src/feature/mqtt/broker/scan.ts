// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax, task } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";
import * as z from "zod";

export const SCAN_TYPE = "mqtt_scan";

/** The MQTT scanner for the task notification rule. A rack has a configured broker
 * once it holds one. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.mqtt.brokers.retrieve({ where: { rack: { eq: rack } }, limit: 1 }))
      .length > 0,
};

export const BROWSE_COMMAND_TYPE = "browse";

export const BROWSE_SPARKPLUG_COMMAND_TYPE = "browse_sparkplug";

export const SAMPLE_COMMAND_TYPE = "sample";

export const SCAN_SCHEMAS = {
  type: z.literal(SCAN_TYPE),
  config: record.nullishToEmpty(),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

/** @returns the MQTT scan task of the rack. */
export const retrieveScanTask = async (
  client: Synnax,
  rack: rack.Key,
): Promise<task.Task<typeof SCAN_SCHEMAS>> =>
  await client.tasks.retrieve({
    type: SCAN_TYPE,
    rack,
    one: true,
    schemas: SCAN_SCHEMAS,
  });
