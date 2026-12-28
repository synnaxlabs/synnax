// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";

/** An input of a task. Some kinds of input take no scale. */
export interface Input {
  key: string;
  scale?: scale.Key;
}

/** @returns the scale of each input that has one. */
export const keysOf = (inputs: Input[]): scale.Key[] =>
  inputs.flatMap((input) => (input.scale == null ? [] : [input.scale]));
