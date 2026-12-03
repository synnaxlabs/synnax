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

import { Category } from "@/feature/schematic/category";
import { useClipboard } from "@/feature/schematic/properties";
import { PROPERTIES_TRIGGERS } from "@/feature/schematic/triggers";
import { Session } from "@/session";

const CONFIG: Triggers.ModeConfig<keyof typeof PROPERTIES_TRIGGERS | "none"> = {
  defaultMode: "none",
  modes: {
    none: [],
    ...record.map(PROPERTIES_TRIGGERS, (trigger) => [trigger]),
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

// Above the canvas's own copy and paste keys.
const PRIORITY = 1;

/**
 * Binds ⌥⌘C, which copies the properties of the one selected element, and ⌥⌘V, which
 * pastes all copied properties onto the selection. They act only while the canvas has
 * the focus. Render inside the schematic in edit mode.
 */
export const PropertiesKeys = (): null => {
  const { hasFocus } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const { copy, paste } = useClipboard();
  Triggers.use({
    triggers: FLATTENED,
    priority: PRIORITY,
    enabled: hasFocus,
    callback: ({ triggers, stage, stopPropagation }) => {
      if (stage !== "start") return;
      const mode = Triggers.determineMode(CONFIG, triggers);
      if (mode === "none") return;
      stopPropagation();
      const { selected } = getState();
      if (mode === "copy") copy(selected);
      else paste(selected, Category.KEYS);
    },
  });
  return null;
};
