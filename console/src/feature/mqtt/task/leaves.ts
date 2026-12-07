// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { json } from "@synnaxlabs/x";

/** A value that a browsed payload offers. */
export interface Leaf extends Pick<
  json.InferredField,
  "pointer" | "type" | "kind" | "timeFormat" | "enumLabels" | "constant" | "optional"
> {}

/** @returns one leaf for each scalar of a browsed payload. */
export const createLeaves = (scalars: json.InferredField[]): Leaf[] =>
  scalars.map(
    ({ pointer, type, kind, timeFormat, enumLabels, constant, optional }) => ({
      pointer,
      type,
      kind,
      timeFormat,
      enumLabels,
      constant,
      optional,
    }),
  );

/** @returns the leaf of a payload that is not JSON, which reads it as one string. */
export const createRawLeaf = (): Leaf => ({
  pointer: "",
  type: "string",
  kind: "string",
  enumLabels: [],
  constant: false,
  optional: false,
});
