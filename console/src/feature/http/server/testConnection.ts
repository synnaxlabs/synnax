// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, TimeSpan } from "@synnaxlabs/client";
import * as z from "zod";

import { SCAN_TYPE } from "@/feature/http/device/scan";
import type { FormValues } from "@/feature/http/server/queries";
import { Device } from "@/platform/device";
import { HTTP } from "@/platform/http";

// The Driver waits at most this long for the health check, as its scan task runs one
// command at a time.
const MAX_TIMEOUT = TimeSpan.seconds(10);
// The reply also waits for the answer of the Core.
const MARGIN = TimeSpan.seconds(15);

/**
 * Sends the health check of a server once, through the scan task of its rack. The
 * server need not be saved.
 * @throws the reason that the health check fails.
 */
export const testConnection = async (
  client: Synnax,
  values: FormValues,
): Promise<void> => {
  const { key: _, status: __, ...server } = values;
  const requested = new TimeSpan(server.timeout);
  const wait = requested.greaterThan(MAX_TIMEOUT) ? MAX_TIMEOUT : requested;
  await Device.testConnection(
    client,
    { type: SCAN_TYPE, rack: server.rack },
    { timeout: wait.add(MARGIN), args: { server }, sources: HTTP.grantSources(values) },
  );
};

const healthCheckFailureZ = z.object({
  cause: z.object({
    details: z.object({ data: z.object({ healthCheckFailed: z.literal(true) }) }),
  }),
});

/**
 * @returns whether the server answered and took the login, but failed the health check.
 */
export const isHealthCheckFailure = (error: unknown): boolean =>
  healthCheckFailureZ.safeParse(error).success;
