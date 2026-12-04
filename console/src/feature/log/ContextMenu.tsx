// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { Access, Log } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Export } from "@/platform/export";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { Session } from "@/session";

export interface ContextMenuProps {
  /** The keys of the logs the menu acts on. */
  keys: log.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Edits the name of the log. Without it, Rename is absent. */
  onRename?: (record: log.Log) => void;
  /** The key that renames on this surface. The Rename item shows it and binds nothing. */
  renameTrigger?: Triggers.Trigger;
  /** Items the surface adds after Rename, such as Group selection in a tree. */
  editMenuItems?: ReactNode;
  /** Items the surface adds among the copy and export items. */
  extraMenuItems?: ReactNode;
}

const toResource = Tree.toResource("log");

const retrieve: Tree.Retrieve = async (client, key) => await client.logs.retrieve(key);

/** The menu for logs, wherever a log shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  onRename,
  renameTrigger,
  editMenuItems,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const logs = Log.useResultMultiple({ keys }).data ?? [];
  const ids = log.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const dispatch = Session.useDispatch();
  const handleLink = Core.useCopyLinkToClipboard();
  const handleExport = Export.useResource();
  const confirm = Modals.useConfirmDelete({ type: "Log" });
  const { update: handleDelete } = Log.useDelete({
    beforeUpdate: async () => {
      if (!(await confirm(logs))) return false;
      dispatch(Session.Log.remove({ keys }));
      return true;
    },
  });
  // A click on empty space, or logs that still load, leave nothing to act on.
  if (logs.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = logs.length === 1 ? logs[0] : null;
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
      <Tree.CopyContextMenuItem resources={logs.map(toResource)} />
      {single != null && (
        <>
          <Export.ContextMenuItem
            onClick={() => handleExport(log.resourceID(single.key))}
          />
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({
                name: single.name,
                resourceID: log.resourceID(single.key),
              })
            }
          />
          <Tree.CopyPropertiesContextMenuItem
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
