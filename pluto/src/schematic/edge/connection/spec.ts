// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Segmented } from "@/schematic/edge/common/segmented";
import type { Spec } from "@/schematic/edge/spec";

/** spec draws a connection as a thin plain line, as from an instrument to a pipe. */
export const spec: Spec<"connection", schematic.ConnectionEdgeConfig> =
  Segmented.createSpec("connection", "Connection", {});
