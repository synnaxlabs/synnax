// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ranger } from "@synnaxlabs/client";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Ranger } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Sift } from "@/feature/sift";
import { Range } from "@/platform/range";
import { RecordPage } from "@/platform/record-page";

export interface ContextMenuProps extends Pick<Menu.ContextMenuMenuProps, "keys"> {
  /** The range of the page. The header already opens and plots it. */
  pageKey: ranger.Key;
}

const REPLACED_ITEMS: Range.MenuItemKey[] = ["open", "plot"];

/** The range menu, for the range of the page or for a parent in its header. */
export const ContextMenu = ({ keys, pageKey }: ContextMenuProps): ReactElement => {
  const range = Ranger.useResult({ key: keys[0] }).data;
  const focusName = RecordPage.useFocusName();
  const isPage = keys[0] === pageKey;
  return (
    <Range.ContextMenu
      keys={keys}
      replacedItems={isPage ? REPLACED_ITEMS : undefined}
      onRename={isPage ? focusName : undefined}
      extraMenuItems={
        range != null && (
          <Sift.Range.UploadMenuItem rangeKey={range.key} rangeName={range.name} />
        )
      }
    />
  );
};
