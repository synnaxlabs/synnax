// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type Synnax, type task } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";
import * as z from "zod";

/** The key that a rack lists in its integrations when its Driver runs Kafka. */
export const INTEGRATION_KEY = rack.integrationZ.enum.kafka;

/** The make of the legacy Kafka devices, which the device tree still names. */
export const MAKE = "kafka";

export const SCAN_TYPE = "kafka_scan";

/** The Kafka scanner for the task notification rule. A rack has a configured cluster
 * once it holds one. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.kafka.clusters.retrieve({ where: { rack: { eq: rack } }, limit: 1 }))
      .length > 0,
};

export const SCAN_SCHEMAS = {
  type: z.literal(SCAN_TYPE),
  config: record.nullishToEmpty(),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;
