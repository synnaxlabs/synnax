// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type task } from "@synnaxlabs/client";
import * as z from "zod";

export const PREFIX = "link";

export const COPY_TYPE = link.copy.TASK_TYPE;

/** Starts the key of the progress status of the copy to each Core. */
export const PROGRESS_KEY_PREFIX = `${COPY_TYPE}:`;

/** Starts the key of the progress status of the ranges to each Core. */
export const RANGES_PROGRESS_KEY_PREFIX = `${COPY_TYPE}_ranges:`;

export const deployCopyConfigZ = link.copy.configZ.extend({
  sources: link.copy.sourceZ
    .array()
    .refine((sources) => sources.some(({ excluded }) => !excluded), {
      error: "Choose something to copy",
    }),
});

export const COPY_SCHEMAS = {
  type: z.literal(COPY_TYPE),
  config: link.copy.configZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type CopySchemas = typeof COPY_SCHEMAS;
