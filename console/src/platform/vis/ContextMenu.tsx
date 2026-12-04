// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { Access, type Flux } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import type { FC, ReactElement, ReactNode } from "react";

import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Export } from "@/platform/export";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

export interface ContextMenuProps<K extends string, R extends record.KeyedNamed<K>> {
  /** The keys of the visualizations the menu acts on. */
  keys: K[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Edits the name of the visualization. Without it, Rename is absent. */
  onRename?: (record: R) => void;
  /** The key that renames on this surface. Rename shows it and binds nothing. */
  renameTrigger?: Triggers.Trigger;
  /** Items the surface adds after Rename, such as Group selection in a tree. */
  editMenuItems?: ReactNode;
  /** Items the surface adds among the copy and export items. */
  extraMenuItems?: ReactNode;
}

export interface CreateContextMenuParams<
  K extends string,
  R extends record.KeyedNamed<K>,
> {
  /** The resource type of the visualization. */
  type: resource.Type;
  /** What the visualization is called in the delete prompt, such as "Line plot". */
  typeName: string;
  /** The icon of the delete prompt. Defaults to the one named by `typeName`. */
  icon?: string;
  resourceID: resource.CreateID<K>;
  retrieve: Tree.Retrieve;
  useResultMultiple: Flux.UseResult<{ keys: K[] }, R[]>;
  useDelete: Flux.UseUpdate<K | K[]>;
  /** Removes the window state of deleted visualizations. */
  remove: (payload: { keys: K[] }) => Session.Action;
}

/** Creates the menu of a visualization type, wherever a visualization of it shows. */
export const createContextMenu = <K extends string, R extends record.KeyedNamed<K>>({
  type,
  typeName,
  icon,
  resourceID,
  retrieve,
  useResultMultiple,
  useDelete,
  remove,
}: CreateContextMenuParams<K, R>): FC<ContextMenuProps<K, R>> => {
  const toResource = Tree.toResource(type);
  const ContextMenu = ({
    keys,
    primaryMenuItems,
    onRename,
    renameTrigger,
    editMenuItems,
    extraMenuItems,
  }: ContextMenuProps<K, R>): ReactElement => {
    const records = useResultMultiple({ keys }).data ?? [];
    const ids = resourceID(keys);
    const canUpdate = Access.useUpdateGranted(ids);
    const canDelete = Access.useDeleteGranted(ids);
    const dispatch = Session.useDispatch();
    const handleLink = Core.useCopyLinkToClipboard();
    const handleExport = Export.useResource();
    const confirm = Modals.useConfirmDelete({ type: typeName, icon });
    const { update: handleDelete } = useDelete({
      beforeUpdate: async () => {
        if (!(await confirm(records))) return false;
        dispatch(remove({ keys }));
        return true;
      },
    });
    // A click on empty space, or records that still load, leave nothing to act on.
    if (records.length === 0)
      return (
        <Base.Menu>
          <Base.ReloadConsoleItem />
        </Base.Menu>
      );
    const single = records.length === 1 ? records[0] : null;
    return (
      <Base.Menu>
        {primaryMenuItems}
        <Menu.Divider />
        {canUpdate && (
          <>
            {single != null && onRename != null && (
              <Base.RenameItem
                onClick={() => onRename(single)}
                triggerIndicator={renameTrigger}
              />
            )}
            {editMenuItems}
          </>
        )}
        <Menu.Divider />
        <Tree.CopyContextMenuItem resources={records.map(toResource)} />
        {single != null && (
          <>
            <Export.ContextMenuItem
              onClick={() => handleExport(resourceID(single.key))}
            />
            <Link.CopyContextMenuItem
              onClick={() =>
                handleLink({ name: single.name, resourceID: resourceID(single.key) })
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
        {canDelete && <Base.DeleteItem onClick={() => handleDelete(keys)} />}
        <Menu.Divider />
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  };
  return ContextMenu;
};
