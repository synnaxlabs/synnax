// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, ICD } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { useDeleteModal } from "@/feature/icd/Delete";
import { useImport } from "@/feature/icd/useImport";
import { useOpen } from "@/feature/icd/useOpen";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Handle } from "@/platform/handle";
import { Link } from "@/platform/link";
import { Tree } from "@/platform/tree";

/** An item of the ICD menu that a surface can replace with its own. */
export type MenuItemKey = "open";

export interface ContextMenuProps {
  /** The keys of the ICDs the menu acts on. */
  keys: icd.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Items the menu leaves out because the primary items of the surface do the same. */
  replacedItems?: readonly MenuItemKey[];
  /** Edits the name of the ICD. Without it, Rename is absent. */
  onRename?: (record: icd.ICD) => void;
  /** Items the surface adds after the link item. */
  extraMenuItems?: ReactNode;
}

const NO_ITEMS: readonly MenuItemKey[] = [];

const toResource = Tree.toResource("icd");

const retrieve: Tree.Retrieve = async (client, key) =>
  await client.icds.retrieve({ key });

/** The menu for ICDs, wherever an ICD shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  replacedItems = NO_ITEMS,
  onRename,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const icds = ICD.useResultMultiple({ keys }).data ?? [];
  const ids = icd.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const open = useOpen();
  const handleImport = useImport();
  const handleLink = Core.useCopyLinkToClipboard();
  const openDelete = useDeleteModal();
  // A click on empty space, or ICDs that still load, leave nothing to act on.
  if (icds.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = icds.length === 1 ? icds[0] : null;
  return (
    <Base.Menu>
      {primaryMenuItems}
      <Menu.Divider />
      {single != null && !replacedItems.includes("open") && (
        <Menu.Item itemKey="open" onClick={() => open(single.key)}>
          <Icon.Edit />
          Open
        </Menu.Item>
      )}
      {canUpdate && (
        <>
          {single != null && onRename != null && (
            <>
              <Base.RenameItem onClick={() => onRename(single)} />
              <Handle.ChangeMenuItem id={icd.resourceID(single.key)} />
            </>
          )}
          {single != null && (
            <Menu.Item itemKey="import" onClick={() => handleImport(single.key)}>
              <Icon.Import />
              Import
            </Menu.Item>
          )}
        </>
      )}
      <Menu.Divider />
      {single != null && (
        <>
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({ name: single.name, resourceID: icd.resourceID(single.key) })
            }
          />
          <Tree.CopyJSONContextMenuItem
            resource={toResource(single)}
            retrieve={retrieve}
          />
        </>
      )}
      {extraMenuItems}
      <Menu.Divider />
      {canDelete && (
        <Base.DeleteItem
          onClick={() =>
            openDelete({ icds: icds.map(({ key, name }) => ({ key, name })) })
          }
        />
      )}
      <Menu.Divider />
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};
