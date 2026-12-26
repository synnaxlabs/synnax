// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { Icon } from "@/icon";
import { Item } from "@/menu/Item";
import { Shortcut } from "@/shortcut";

/** Props for {@link ClipboardItems}. */
export interface ClipboardItemsProps {
  cut: () => void;
  copy: () => void;
  paste: () => void;
  /** Whether there is something to cut and copy. */
  hasSelection: boolean;
}

/**
 * Renders the cut, copy, and paste entries of a context menu, each showing the keys of
 * its command. Render inside a {@link Menu}.
 */
export const ClipboardItems = ({
  cut,
  copy,
  paste,
  hasSelection,
}: ClipboardItemsProps): ReactElement => (
  <>
    <Item
      itemKey="cut"
      onClick={cut}
      disabled={!hasSelection}
      shortcut={Shortcut.CUT_COMMAND}
    >
      <Icon.Cut />
      Cut
    </Item>
    <Item
      itemKey="copy"
      onClick={copy}
      disabled={!hasSelection}
      shortcut={Shortcut.COPY_COMMAND}
    >
      <Icon.Copy />
      Copy
    </Item>
    <Item itemKey="paste" onClick={paste} shortcut={Shortcut.PASTE_COMMAND}>
      <Icon.Paste />
      Paste
    </Item>
  </>
);
