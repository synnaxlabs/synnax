// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { Diagram } from "@/vis/diagram";

/**
 * Cut, copy, and paste for a selection, and Duplicate for symbols and groups. Copy
 * alone for a locked selection, and paste alone for the canvas. Renders nothing in view
 * mode.
 */
export const ClipboardItems = (): ReactElement | null => {
  const { editable, target, locked, cut, copy, paste, duplicate } = useContext();
  if (!editable) return null;
  if (target !== "canvas" && locked)
    return (
      <Menu.Item itemKey="copy" onClick={copy} triggerIndicator={Triggers.COPY}>
        <Icon.Copy />
        Copy
      </Menu.Item>
    );
  const lines = target === "line" || target === "lines";
  if (target !== "canvas")
    return (
      <Diagram.Menu.ClipboardItems
        cut={cut}
        copy={copy}
        paste={paste}
        duplicate={lines ? undefined : duplicate}
        hasSelection
      />
    );
  return (
    <Menu.Item itemKey="paste" onClick={paste} triggerIndicator={Triggers.PASTE}>
      <Icon.Paste />
      Paste
    </Menu.Item>
  );
};
