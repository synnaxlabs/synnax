// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Diagram } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useCanvasArrange } from "@/feature/schematic/arrange";
import { Category } from "@/feature/schematic/category";
import { ARRANGE_COMMANDS, PROPERTIES_COMMANDS } from "@/feature/schematic/commands";
import { useClipboard } from "@/feature/schematic/properties";
import { Session } from "@/session";

type ArrangeCommand = keyof typeof ARRANGE_COMMANDS;

const ENTRIES = record.keys(ARRANGE_COMMANDS);

/**
 * Provides the editing commands of a schematic that the Console adds: the arrange
 * commands, and Copy properties and Paste properties. The palette runs them at any
 * time, and their keys act only while the canvas has the focus, so R opens the Ranges
 * toolbar everywhere else. The symbol under the pointer stays still. Render inside the
 * schematic in edit mode.
 */
export const EditCommands = (): ReactElement => {
  const { hasFocus, hoveredNode } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const arrange = useCanvasArrange();
  const { copy, paste } = useClipboard();
  const handleRun = (command: ArrangeCommand): void =>
    arrange(command, getState().selected, hoveredNode());
  return (
    <Shortcut.Area active keysActive={hasFocus}>
      {ENTRIES.map((command) => (
        <Shortcut.Handler
          key={command}
          command={ARRANGE_COMMANDS[command].key}
          onRun={() => handleRun(command)}
        />
      ))}
      <Shortcut.Handler
        command={PROPERTIES_COMMANDS.copy.key}
        onRun={() => copy(getState().selected)}
      />
      <Shortcut.Handler
        command={PROPERTIES_COMMANDS.paste.key}
        onRun={() => paste(getState().selected, Category.KEYS)}
      />
    </Shortcut.Area>
  );
};
