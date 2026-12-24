// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { bounds } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";

export const DEFAULT_THRESHOLD: bounds.Bounds = { lower: 0.9, upper: 1.1 };

/** numberSource builds the numeric read pipeline for a state channel. */
export const numberSource = (channel: channel.Key): telem.NumberSourceSpec =>
  telem.sourcePipeline("number", {
    connections: [],
    segments: { valueStream: telem.streamChannelValue({ channel }) },
    outlet: "valueStream",
  });
