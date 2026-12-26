// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export * from "@/schematic/node/common/custom/builtin";
export * from "@/schematic/node/common/custom/definition";
export * from "@/schematic/node/common/custom/Drawing";
export type { Reading } from "@/schematic/node/common/custom/motion";
export {
  MotionProvider,
  useMotionContext,
} from "@/schematic/node/common/custom/MotionProvider";
export {
  applies,
  drawn,
  type EntryNames,
  GRAY_ROLE_NAMES,
  grayOf,
  isStateless,
  type Match,
  matched,
  type Paint,
  type StatelessParams,
  type StateValues,
  UNNAMED_VALUES,
  useEntryNames,
  useMatch,
  usePaints,
  type UsePaintsParams,
  type Value,
} from "@/schematic/node/common/custom/paint";
export * from "@/schematic/node/common/custom/render";
export * from "@/schematic/node/common/custom/specCache";
