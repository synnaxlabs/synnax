// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { zod } from "@synnaxlabs/x";
import * as z from "zod";

import { createReplacedZ } from "@/ni/replaced";
import { scale } from "@/scale";

/** Scaled holds the scale of a port. */
export const scaledZ = z.object({
  /**
   * scale is the key of the scale that turns the value of the port into the value of
   * the channel, if any. An output uses it backwards.
   */
  scale: zod.nullToUndefined(scale.keyZ),
  customScale: createReplacedZ(
    "customScale",
    "scale: create a scale with client.scales.create, and set scale to its key. The " +
      "range is now in the unit of the port.",
  ),
});
export interface Scaled extends z.infer<typeof scaledZ> {}
