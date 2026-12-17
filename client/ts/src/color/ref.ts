// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";

import type { Ref } from "@/color/types.gen";

/**
 * @returns the color as a reference: a reference as it is, and any other color as a
 * fixed color.
 * @throws {Error} if the color is not a valid color.
 */
export const toRef = (value: Ref | color.Crude): Ref =>
  typeof value === "object" && "type" in value
    ? value
    : { type: "fixed", value: color.construct(value) };
