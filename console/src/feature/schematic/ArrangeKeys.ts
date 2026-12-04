// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Diagram } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";

import { useCanvasArrange } from "@/feature/schematic/arrange";
import { ARRANGE_TRIGGERS } from "@/feature/schematic/triggers";
import { Session } from "@/session";

const CONFIG: Triggers.ModeConfig<keyof typeof ARRANGE_TRIGGERS | "none"> = {
  defaultMode: "none",
  modes: {
    none: [],
    ...record.map(ARRANGE_TRIGGERS, (trigger) => [trigger]),
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

// Higher than the Ranges toolbar's R, so R rotates while the canvas has the focus.
const PRIORITY = 1;

/**
 * Binds the arrange keys of a schematic in edit mode. They act only while the canvas
 * has the focus, so R opens the Ranges toolbar everywhere else. The symbol under the
 * pointer stays still. Render inside the schematic.
 */
export const ArrangeKeys = (): null => {
  const { hasFocus, hoveredNode } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const arrange = useCanvasArrange();
  Triggers.use({
    triggers: FLATTENED,
    double: true,
    priority: PRIORITY,
    enabled: hasFocus,
    callback: ({ triggers, stage, stopPropagation }) => {
      if (stage !== "start") return;
      const command = Triggers.determineMode(CONFIG, triggers);
      if (command === "none") return;
      stopPropagation();
      arrange(command, getState().selected, hoveredNode());
    },
  });
  return null;
};
