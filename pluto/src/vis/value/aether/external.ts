// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { aether } from "@/aether/aether";
import { Value } from "@/vis/value/aether/value";
import { View } from "@/vis/value/aether/view";

export { boxHeight, unitsLook } from "@/vis/value/aether/sizes";
export * from "@/vis/value/aether/value";
export * from "@/vis/value/aether/view";

export const REGISTRY: aether.ComponentRegistry = {
  [Value.TYPE]: Value,
  [View.TYPE]: View,
};
