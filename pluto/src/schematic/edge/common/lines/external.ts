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
import type { walls } from "@/schematic/edge/common/lines/walls";

export {
  Context,
  useHot,
  useLine,
  useMeet,
  useStore,
} from "@/schematic/edge/common/lines/context";
export { joints } from "@/schematic/edge/common/lines/joints";
export {
  Drawing,
  type DrawingProps,
  Layer,
  type LayerProps,
  Paths,
} from "@/schematic/edge/common/lines/Layer";
export {
  type Body,
  cornerRadius,
  type End,
  jacketWidth,
  type Layout,
  layout,
  type LayoutParams,
  type Line,
  type Pipe,
  solid,
  tubeWidth,
  widthOf,
} from "@/schematic/edge/common/lines/layout";
export {
  createStore,
  DRAFT,
  type Draft,
  type Store,
} from "@/schematic/edge/common/lines/store";

export type Bridge = Crossings.Bridge;
export type Wall = walls.Wall;
export type WallCrossing = walls.Crossing;
export type Label = Labels.Label;
export const { alongOf, areaOf, belowOf, spanOf } = Labels;
