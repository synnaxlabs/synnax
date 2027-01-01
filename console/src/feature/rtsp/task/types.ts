// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rtsp, type task } from "@synnaxlabs/client";
import * as z from "zod";

import { READ_TYPE } from "@/feature/rtsp/types";
import { Task } from "@/platform/task";

export { PREFIX, READ_TYPE } from "@/feature/rtsp/types";

/** Matches a query parameter that some cameras take a password in. */
const PASSWORD_PARAMETER = /[?&](?:password|passwd|pwd|pass)=[^&]/i;

const warnOfPassword = ({ value, issues }: z.core.ParsePayload<string>) => {
  if (!PASSWORD_PARAMETER.test(value)) return;
  issues.push({
    continue: true,
    code: "custom",
    message:
      "Everyone who can see this task can read the password in the path. Set it in the connection of the camera instead.",
    params: { variant: "warning" },
    input: value,
  });
};

export const deployReadConfigZ = rtsp.readConfigZ.extend({
  device: Task.deviceKeyZ,
  path: rtsp.readConfigZ.shape.path
    .unwrap()
    .min(1, "Path is required")
    .check(warnOfPassword),
});

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: rtsp.readConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;
