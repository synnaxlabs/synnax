// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";

/**
 * @returns whether the scale takes a reading in the unit. An empty unit is one that
 * nobody stated, so it fits every scale.
 */
export const fits = (
  { inputUnit }: Pick<scale.Scale, "inputUnit">,
  unit: string,
): boolean => unit === "" || inputUnit === "" || inputUnit === unit;
