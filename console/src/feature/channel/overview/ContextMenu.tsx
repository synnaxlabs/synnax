// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { ContextMenu as Base, type MenuItemKey } from "@/feature/channel/ContextMenu";
import { RecordPage } from "@/platform/record-page";

export interface ContextMenuProps {
  /** The channel of the page, or none over another record that the page names. */
  keys: channel.Key[];
}

const REPLACED_ITEMS: MenuItemKey[] = ["open", "plot"];

/** The channel menu, less the items that the header already shows. */
export const ContextMenu = ({ keys }: ContextMenuProps): ReactElement => (
  <Base
    keys={keys}
    replacedItems={REPLACED_ITEMS}
    onRename={RecordPage.useFocusName()}
  />
);
