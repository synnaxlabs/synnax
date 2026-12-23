// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";

import type { Core } from "@/core";
import type { Bridge } from "@/native/bridge";

/** @returns a snapshot of a Core that records, changed by the given fields. */
export const pretendSnapshot = (
  condition: Core.Condition = "running",
): Core.Snapshot => ({
  host: "test-cell-2",
  condition,
  state: {
    version: "0.63.0",
    phase: "running",
    step: "driver",
    process: 412,
    started: TimeStamp.now().sub(TimeSpan.hours(27)),
    updated: TimeStamp.now(),
    addresses: [{ host: "test-cell-2:9090", secure: false }],
    activities: [
      { type: "task", name: "Tank pressures" },
      { type: "task", name: "Load cells" },
      { type: "writer", name: "Valve control" },
    ],
  },
});

/** @returns a native side with a Core that is always in the given state. */
export const pretend = (snapshot: Core.Snapshot): Bridge => ({
  watch: (onChange) => {
    onChange(snapshot);
    return () => {};
  },
  openWindow: async () => {},
  closePanel: async () => {},
  resizePanel: async () => {},
});
