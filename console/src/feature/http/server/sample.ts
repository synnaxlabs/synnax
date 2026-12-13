// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type http,
  type icd,
  status,
  type Synnax,
  type task,
  TimeSpan,
} from "@synnaxlabs/client";

import {
  SAMPLE_COMMAND_TYPE,
  SCAN_SCHEMAS,
  SCAN_TYPE,
} from "@/feature/http/device/scan";

/** The request that a read endpoint sends. */
export type SampleRequest = Pick<
  http.ReadEndpoint,
  "method" | "path" | "queryParams" | "headers" | "body"
>;

/** The scan task of a rack, which sends the samples of its servers. */
export type ScanTask = task.Task<typeof SCAN_SCHEMAS>;

/** @returns the scan task of the rack of a server. */
export const retrieveScanTask = async (
  client: Synnax,
  server: Pick<http.server.Server, "rack">,
): Promise<ScanTask> =>
  await client.tasks.retrieve({
    type: SCAN_TYPE,
    rack: server.rack,
    one: true,
    schemas: SCAN_SCHEMAS,
  });

// The Driver waits at most this long for the response of a sample, as its scan task
// runs one command at a time.
const SAMPLE_MAX_TIMEOUT = TimeSpan.seconds(10);
// The reply also waits for the answer of the Core.
const SAMPLE_MARGIN = TimeSpan.seconds(15);

/**
 * Sends a request to a server once, through the scan task of its rack.
 * @returns the response as a person reads it, and its shape when it is JSON.
 * @throws {Error} with the status of the scan task when the request fails, such as when
 * the server is unreachable, rejects the request, or answers with too large a body.
 */
export const sample = async (
  scanTask: ScanTask,
  server: Pick<http.server.Server, "key" | "timeout">,
  { method, path, queryParams, headers, body }: SampleRequest,
): Promise<icd.ShapesResponse> => {
  const requested = new TimeSpan(server.timeout);
  const wait = requested.greaterThan(SAMPLE_MAX_TIMEOUT)
    ? SAMPLE_MAX_TIMEOUT
    : requested;
  const res = await scanTask.executeCommandSync({
    type: SAMPLE_COMMAND_TYPE,
    timeout: wait.add(SAMPLE_MARGIN),
    args: {
      server: server.key,
      endpoint: { method, path, queryParams, headers, body },
    },
  });
  if (res.variant === "error") throw status.toError(res);
  const data = res.details?.data;
  if (data == null) throw new Error("The reply of the sample holds no response");
  return data;
};
