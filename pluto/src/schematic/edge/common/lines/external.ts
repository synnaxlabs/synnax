// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Crossings } from "@/schematic/edge/common/lines/crossings";
import { Labels } from "@/schematic/edge/common/lines/labels";

export {
  type Body,
  cornerRadius,
  type End,
  jacketWidth,
  layout,
  type LayoutParams,
  type Line,
  type Pipe,
  tubeWidth,
} from "@/schematic/edge/common/lines/layout";

export type Bridge = Crossings.Bridge;
export type Label = Labels.Label;
export const { alongOf, belowOf, spanOf } = Labels;
