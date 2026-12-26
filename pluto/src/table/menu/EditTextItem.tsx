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
import type { ReactElement } from "react";

import { EDIT_TEXT_COMMAND } from "@/table/commands";
import { useCanEditText } from "@/table/edits";
import { useContext } from "@/table/menu/context";

/** Edit text, for one text cell in edit mode. Renders nothing otherwise. */
export const EditTextItem = (): ReactElement | null => {
  const { editable, cells, editText } = useContext();
  const canEdit = useCanEditText(cells);
  if (!editable || !canEdit) return null;
  return (
    <Menu.Item itemKey="editText" onClick={editText} shortcut={EDIT_TEXT_COMMAND}>
      <Icon.Rename />
      Edit text
    </Menu.Item>
  );
};
