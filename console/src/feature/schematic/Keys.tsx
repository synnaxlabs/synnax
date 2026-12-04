// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Diagram } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useCanvasArrange } from "@/feature/schematic/arrange";
import { Category } from "@/feature/schematic/category";
import { ARRANGE_COMMANDS } from "@/feature/schematic/commands";
import { useClipboard } from "@/feature/schematic/properties";
import { PROPERTIES_TRIGGERS } from "@/feature/schematic/triggers";
import { Session } from "@/session";

type ArrangeCommand = keyof typeof ARRANGE_COMMANDS;

const ENTRIES = record.keys(ARRANGE_COMMANDS);

const CONFIG: Triggers.ModeConfig<keyof typeof PROPERTIES_TRIGGERS | "none"> = {
  defaultMode: "none",
  modes: {
    none: [],
    ...record.map(PROPERTIES_TRIGGERS, (trigger) => [trigger]),
  },
};

const FLATTENED = Triggers.flattenConfig(CONFIG);

interface ProvideProps {
  command: ArrangeCommand;
  onRun: (command: ArrangeCommand) => void;
}

const Provide = ({ command, onRun }: ProvideProps): null => {
  Shortcut.useCommand(ARRANGE_COMMANDS[command].key, () => onRun(command));
  return null;
};

/**
 * Provides the editing keys of a schematic that the Console adds: the arrange commands,
 * and ⌥⌘C and ⌥⌘V, which copy the properties of the one selected element and paste them
 * onto the selection. The palette runs the arrange commands at any time, and every key
 * acts only while the canvas has the focus, so R opens the Ranges toolbar everywhere
 * else. The symbol under the pointer stays still. Render inside the schematic in edit
 * mode.
 */
export const Keys = (): ReactElement => {
  const { hasFocus, hoveredNode } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const arrange = useCanvasArrange();
  const { copy, paste } = useClipboard();
  Triggers.use({
    triggers: FLATTENED,
    // A quick second press is a double press, and acts again.
    double: true,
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
  const handleRun = (command: ArrangeCommand): void =>
    arrange(command, getState().selected, hoveredNode());
  return (
    <Shortcut.Area active keysActive={hasFocus}>
      {ENTRIES.map((command) => (
        <Provide key={command} command={command} onRun={handleRun} />
      ))}
    </Shortcut.Area>
  );
};
