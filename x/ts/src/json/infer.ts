// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { InferredContainer, InferredField } from "@/json/types.gen";

/**
 * @returns a key for a shape that stays the same across samples while its sets of field
 * and container pointers do.
 */
export const shapeKey = ({
  fields,
  containers,
}: {
  fields: Pick<InferredField, "pointer">[];
  containers: Pick<InferredContainer, "pointer">[];
}): string =>
  // A pointer is empty or starts with a slash, so the mark of a container starts none.
  [
    ...fields.map(({ pointer }) => pointer),
    ...containers.map(({ pointer }) => `[]${pointer}`),
  ]
    .sort()
    .join("\n");
