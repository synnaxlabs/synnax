// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export * from "@/schematic/node/common/handle/Boundary";
export * from "@/schematic/node/common/handle/Handle";
export * from "@/schematic/node/common/handle/Linear";
export {
  EndsProvider,
  type Held,
  type HeldLine,
  occupiedOf,
  OccupiedProvider,
  type Tube,
  useEnds,
  useHeld,
} from "@/schematic/node/common/handle/occupied";
export * from "@/schematic/node/common/handle/position";
export * from "@/schematic/node/common/handle/Rectangle";
export {
  createStarts,
  type Starts,
  StartsProvider,
  useReportStarts,
} from "@/schematic/node/common/handle/starts";
