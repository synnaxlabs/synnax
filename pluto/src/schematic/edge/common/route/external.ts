// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export { join, type Junction } from "@/schematic/edge/common/route/join";
export {
  type Cache,
  createCache,
  DEFAULT_OPTIONS,
  type Fixed,
  type Obstacle,
  type Options,
  OUTWARD,
  owes,
  type Request,
  route,
  type RouteParams,
  simplify,
  TUCK,
} from "@/schematic/edge/common/route/route";
export { toSegments } from "@/schematic/edge/common/route/segments";
