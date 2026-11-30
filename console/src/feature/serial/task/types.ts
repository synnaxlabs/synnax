// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial, type task } from "@synnaxlabs/client";
import { z } from "zod";

import { Task } from "@/platform/task";

export const PREFIX = "serial";

export const READ_TYPE = `${PREFIX}_read`;

export const deployReadConfigZ = serial.readConfigZ.extend({ device: Task.deviceKeyZ });

export const READ_SCHEMAS = {
  type: z.literal(READ_TYPE),
  config: serial.readConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type ReadSchemas = typeof READ_SCHEMAS;
