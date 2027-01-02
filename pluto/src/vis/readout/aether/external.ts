// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { aether } from "@/aether/aether";
import { Numeric } from "@/vis/readout/aether/numeric";
import { Text } from "@/vis/readout/aether/text";
import { View } from "@/vis/readout/aether/view";

export * from "@/vis/readout/aether/numeric";
export { unitsLook } from "@/vis/readout/aether/sizes";
export * from "@/vis/readout/aether/text";
export * from "@/vis/readout/aether/view";

export const REGISTRY: aether.ComponentRegistry = {
  [Numeric.TYPE]: Numeric,
  [Text.TYPE]: Text,
  [View.TYPE]: View,
};
