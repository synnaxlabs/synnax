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

/** Props for {@link ClipboardItems}. The menu leaves out an entry with no handler. */
export interface ClipboardItemsProps {
  cut?: () => void;
  copy?: () => void;
  paste?: () => void;
}

/**
 * Renders the cut, copy, and paste entries of a context menu, each showing the keys of
 * its command. Render inside a {@link Menu}.
 */
export const ClipboardItems = ({
  cut,
  copy,
  paste,
}: ClipboardItemsProps): ReactElement => (
  <>
    {cut != null && (
      <Item itemKey="cut" onClick={cut} shortcut={Shortcut.CUT_COMMAND}>
        <Icon.Cut />
        Cut
      </Item>
    )}
    {copy != null && (
      <Item itemKey="copy" onClick={copy} shortcut={Shortcut.COPY_COMMAND}>
        <Icon.Copy />
        Copy
      </Item>
    )}
    {paste != null && (
      <Item itemKey="paste" onClick={paste} shortcut={Shortcut.PASTE_COMMAND}>
        <Icon.Paste />
        Paste
      </Item>
    )}
  </>
);
