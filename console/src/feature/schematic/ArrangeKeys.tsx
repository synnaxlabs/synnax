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
import { ARRANGE_COMMANDS } from "@/feature/schematic/commands";
import { Session } from "@/session";

type ArrangeCommand = keyof typeof ARRANGE_COMMANDS;

const ENTRIES = record.keys(ARRANGE_COMMANDS);

interface ProvideProps {
  command: ArrangeCommand;
  onRun: (command: ArrangeCommand) => void;
}

const Provide = ({ command, onRun }: ProvideProps): null => {
  Shortcut.useCommand(ARRANGE_COMMANDS[command].key, () => onRun(command));
  return null;
};

/**
 * Provides the arrange commands of a schematic in edit mode. The palette runs them at
 * any time, and their keys act only while the canvas has the focus, so R opens the
 * Ranges toolbar everywhere else. The symbol under the pointer stays still. Render
 * inside the schematic.
 */
export const ArrangeKeys = (): ReactElement => {
  const { hasFocus, hoveredNode } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const arrange = useCanvasArrange();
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
