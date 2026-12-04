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
import { Category } from "@/feature/schematic/category";
import { useClipboard } from "@/feature/schematic/properties";
import { ARRANGE_TRIGGERS, PROPERTIES_TRIGGERS } from "@/feature/schematic/triggers";
import { Session } from "@/session";

type Command =
  keyof typeof ARRANGE_TRIGGERS | "copyProperties" | "pasteProperties" | "none";

const CONFIG: Triggers.ModeConfig<Command> = {
  defaultMode: "none",
  modes: {
    none: [],
    ...record.map(ARRANGE_TRIGGERS, (trigger) => [trigger]),
    copyProperties: [PROPERTIES_TRIGGERS.copy],
    pasteProperties: [PROPERTIES_TRIGGERS.paste],
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

// Higher than the Ranges toolbar's R, so R rotates while the canvas has the focus.
const PRIORITY = 1;

/**
 * Binds the editing keys of a schematic that the Console adds: the arrange keys, and
 * ⌥⌘C and ⌥⌘V, which copy the properties of the one selected element and paste them
 * onto the selection. They act only while the canvas has the focus, so R opens the
 * Ranges toolbar everywhere else. The symbol under the pointer stays still. Render
 * inside the schematic in edit mode.
 */
export const Keys = (): null => {
  const { hasFocus, hoveredNode } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const arrange = useCanvasArrange();
  const { copy, paste } = useClipboard();
  Triggers.use({
    triggers: FLATTENED,
    // A quick second press is a double press, and acts again.
    double: true,
    priority: PRIORITY,
    enabled: hasFocus,
    callback: ({ triggers, stage, stopPropagation }) => {
      if (stage !== "start") return;
      const command = Triggers.determineMode(CONFIG, triggers);
      if (command === "none") return;
      stopPropagation();
      const { selected } = getState();
      if (command === "copyProperties") copy(selected);
      else if (command === "pasteProperties") paste(selected, Category.KEYS);
      else arrange(command, selected, hoveredNode());
    },
  });
  return null;
};
