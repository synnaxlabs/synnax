// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { ReactElement } from "react";

import { Category } from "@/feature/table/category";
import { PROPERTIES_COMMANDS } from "@/feature/table/commands";
import { useClipboard } from "@/feature/table/properties";
import { Session } from "@/session";

/** Provides Copy properties and Paste properties for the selected cells. */
export const PropertiesCommands = (): ReactElement => {
  const selected = Session.Table.useSelectSelectedCellKeys();
  const { copy, paste } = useClipboard();
  return (
    <>
      <Shortcut.Handler
        command={PROPERTIES_COMMANDS.copy.key}
        onRun={() => copy(selected)}
      />
      <Shortcut.Handler
        command={PROPERTIES_COMMANDS.paste.key}
        onRun={() => paste(selected, Category.KEYS)}
      />
    </>
  );
};
