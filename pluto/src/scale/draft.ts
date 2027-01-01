// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import type { closedBounds } from "@synnaxlabs/x";

/** What a new scale starts with: a scale without its key and its uses. */
export type Draft = Omit<scale.Scale, "key" | "uses">;

/**
 * @returns the draft of a two point scale over the range of an input. It leaves each
 * reading as it is until the user edits it.
 */
export const createDraft = (
  name: string,
  rawUnit: string,
  { lower, upper }: closedBounds.ClosedBounds,
): Draft => ({
  handle: "",
  name,
  rawUnit,
  scaledUnit: "",
  curve: {
    type: "map",
    raw: { lower, upper },
    scaled: { lower, upper },
  },
  serialNumber: "",
});
