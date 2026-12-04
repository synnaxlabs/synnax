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
import type { ReactElement } from "react";

import { Category } from "@/feature/schematic/category";
import { PROPERTIES_COMMANDS } from "@/feature/schematic/commands";
import { useClipboard } from "@/feature/schematic/properties";
import { Session } from "@/session";

/**
 * Provides Copy properties and Paste properties for the selection. The palette runs
 * them at any time, and their keys act only while the canvas has the focus. Render
 * inside the schematic in edit mode.
 */
export const PropertiesKeys = (): ReactElement => {
  const { hasFocus } = Diagram.useContext();
  const getState = Session.Schematic.useGet();
  const { copy, paste } = useClipboard();
  return (
    <Shortcut.Area active keysActive={hasFocus}>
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
