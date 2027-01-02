// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import * as z from "zod";

export const lookZ = z.object({
  /** The size in pixels. */
  size: z.number(),
  weight: z.number(),
  /** Absent when the theme picks the color. */
  color: color.colorZ.optional(),
});

/** What a text reference resolves to: how its text draws. */
export interface Look extends z.infer<typeof lookZ> {}

/** How text draws while the style that it points at is not loaded. */
export const UNLOADED: Look = { size: 14, weight: 400 };
