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

import { DUPLICATE_TRIGGER } from "@/vis/diagram/useTriggers";

/** Props for {@link ClipboardItems}. */
export interface ClipboardItemsProps {
  cut: () => void;
  copy: () => void;
  paste: () => void;
  /** Duplicates the selection. Without it, the menu has no Duplicate. */
  duplicate?: () => void;
  hasSelection: boolean;
}

/**
 * Renders the cut, copy, paste, and duplicate entries of a diagram context menu, wired
 * to the triggers from the diagram's useClipboard. Render inside a {@link Menu}.
 */
export const ClipboardItems = ({
  cut,
  copy,
  paste,
  duplicate,
  hasSelection,
}: ClipboardItemsProps): ReactElement => (
  <>
    <Menu.Item
      itemKey="cut"
      onClick={cut}
      disabled={!hasSelection}
      triggerIndicator={Triggers.CUT}
    >
      <Icon.Cut />
      Cut
    </Menu.Item>
    <Menu.Item
      itemKey="copy"
      onClick={copy}
      disabled={!hasSelection}
      triggerIndicator={Triggers.COPY}
    >
      <Icon.Copy />
      Copy
    </Menu.Item>
    <Menu.Item itemKey="paste" onClick={paste} triggerIndicator={Triggers.PASTE}>
      <Icon.Paste />
      Paste
    </Menu.Item>
    {duplicate != null && (
      <Menu.Item
        itemKey="duplicate"
        onClick={duplicate}
        disabled={!hasSelection}
        triggerIndicator={DUPLICATE_TRIGGER}
      >
        <Icon.Copy />
        Duplicate
      </Menu.Item>
    )}
  </>
);
