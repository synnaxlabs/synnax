// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";
import { unit } from "@synnaxlabs/x";

/**
 * @returns whether the scale takes a raw reading in the unit. A unit that nobody
 * stated, or that Synnax does not know, fits every scale. The Core checks the same at
 * deploy.
 */
export const fits = (
  { rawUnit }: Pick<scale.Scale, "rawUnit">,
  inputUnit: string,
): boolean => !unit.differ(rawUnit, inputUnit);
