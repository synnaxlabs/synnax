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

import { TRIGGERS } from "@/feature/schematic/menu/Arrange";
import { type Arrange, useArrange } from "@/feature/schematic/toolbar/arrange";
import { Session } from "@/session";

type Action = keyof typeof TRIGGERS;

const CONFIG: Triggers.ModeConfig<Action | "none"> = {
  defaultMode: "none",
  modes: {
    none: [],
    ...record.map(TRIGGERS, (trigger) => [trigger]),
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

const ACTIONS: Record<Action, (a: Arrange) => void> = {
  rotateRight: (a) => a.handleRotate("clockwise"),
  rotateLeft: (a) => a.handleRotate("counterclockwise"),
  alignLeft: (a) => a.handleAlignToLocation("left"),
  alignCenter: (a) => a.handleAlignAlongDirection("y"),
  alignRight: (a) => a.handleAlignToLocation("right"),
  alignTop: (a) => a.handleAlignToLocation("top"),
  alignMiddle: (a) => a.handleAlignAlongDirection("x"),
  alignBottom: (a) => a.handleAlignToLocation("bottom"),
  spaceAcross: (a) => a.handleDistribute("x"),
  spaceDown: (a) => a.handleDistribute("y"),
};

// Higher than the Ranges toolbar's R, so R rotates while the canvas has the focus.
const PRIORITY = 1;

/**
 * Binds the arrange keys of a schematic in edit mode. They act only while the canvas
 * has the focus, so R opens the Ranges toolbar everywhere else. Render inside the
 * schematic.
 */
export const ArrangeKeys = (): null => {
  const { hasFocus } = Diagram.useContext();
  const selected = Session.Schematic.useSelectSelected();
  const arrange = useArrange(selected);
  Triggers.use({
    triggers: FLATTENED,
    double: true,
    priority: PRIORITY,
    enabled: hasFocus,
    callback: ({ triggers, stage, stopPropagation }) => {
      if (stage !== "start") return;
      const mode = Triggers.determineMode(CONFIG, triggers);
      if (mode === "none") return;
      stopPropagation();
      ACTIONS[mode](arrange);
    },
  });
  return null;
};
