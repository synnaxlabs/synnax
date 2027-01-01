// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/arc/ContextMenu.css";

import { arc, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Arc, Task } from "@synnaxlabs/pluto";
import type { ReactElement, ReactNode } from "react";

import { useCaptureDeploy } from "@/platform/arc/useCaptureDeploy";
import { useRedeploy } from "@/platform/arc/useRedeploy";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Framer } from "@/platform/framer";
import { Handle } from "@/platform/handle";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Panel } from "@/platform/panel";
import { Tree } from "@/platform/tree";

/** An item of the Arc menu that a surface can replace with its own. */
export type MenuItemKey = "edit";

export interface ContextMenuProps {
  /** The keys of the Arcs the menu acts on. */
  keys: arc.Key[];
  /** Items the surface puts first, such as Move to new folder in a tree. */
  primaryMenuItems?: ReactNode;
  /** Items the menu leaves out because the primary items of the surface do the same. */
  replacedItems?: readonly MenuItemKey[];
  /** Edits the name of the Arc. Without it, Rename is absent. */
  onRename?: (record: arc.Arc) => void;
  /** Items the surface adds among the copy and link items. */
  extraMenuItems?: ReactNode;
}

const toResource = Tree.toResource("arc");

const retrieve: Tree.Retrieve = async (client, key) =>
  await client.arcs.retrieve({ key });

const NO_ITEMS: readonly MenuItemKey[] = [];

/** The menu for Arcs, wherever an Arc shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  replacedItems = NO_ITEMS,
  onRename,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const arcs = Arc.useResultMultiple({ keys }).data ?? [];
  const tasks =
    Task.useResultMultiple(keys.length > 0 ? { where: { arcs: keys } } : null).data ??
    [];
  const ids = arc.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const { rename } = Tree.useMenuCommands();
  const canControl = Framer.useCanCommand();
  const captureDeploy = useCaptureDeploy();
  const { update: runCommand } = Task.useCommand({ afterSuccess: captureDeploy });
  const redeploy = useRedeploy({ afterSuccess: captureDeploy });
  const openResource = Panel.useOpenResource();
  const handleLink = Core.useCopyLinkToClipboard();
  const confirm = Modals.useConfirmDelete({ type: "Arc" });
  const { update: handleDelete } = Arc.useDelete({
    beforeUpdate: async () => await confirm(arcs),
  });
  // A click on empty space, or Arcs that still load, leave nothing to act on.
  if (arcs.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = arcs.length === 1 ? arcs[0] : null;
  const stopped = tasks.filter(({ status }) => status?.details.running === false);
  const running = tasks.filter(({ status }) => status?.details.running === true);
  const ignoring = canUpdate ? arcs.filter(arc.ignoresUnits).map(({ key }) => key) : [];
  const outdated = running
    .map((t) => {
      const owner = arc.task.arcKeyOf(t) ?? "";
      const ignoresUnits = ignoring.includes(owner);
      return { arc: owner, task: t.key, drifted: task.drifted(t), ignoresUnits };
    })
    .filter(({ drifted, ignoresUnits }) => drifted || ignoresUnits);
  const command = (targets: task.Task[], type: "start" | "stop") =>
    runCommand(targets.map(({ key }) => ({ task: key, type })));
  return (
    <Base.Menu>
      {primaryMenuItems}
      <Menu.Divider />
      {canControl && (
        <>
          {stopped.length > 0 && (
            <Menu.Item itemKey="start" onClick={() => command(stopped, "start")}>
              <Icon.Play />
              Start
            </Menu.Item>
          )}
          {running.length > 0 && (
            <Menu.Item itemKey="stop" onClick={() => command(running, "stop")}>
              <Icon.Stop />
              Stop
            </Menu.Item>
          )}
          {outdated.length > 0 && (
            <Menu.Item
              className={CSS.BE("arc", "redeploy-item")}
              itemKey="redeploy"
              onClick={() => redeploy(outdated)}
            >
              <Icon.Refresh />
              Redeploy
            </Menu.Item>
          )}
        </>
      )}
      <Menu.Divider />
      {canUpdate && single != null && !replacedItems.includes("edit") && (
        <Menu.Item
          itemKey="edit"
          onClick={() => openResource({ id: arc.resourceID(single.key) })}
        >
          <Icon.Edit />
          Edit
        </Menu.Item>
      )}
      <Menu.Divider />
      {canUpdate && single != null && onRename != null && (
        <>
          <Base.RenameItem onClick={() => onRename(single)} shortcut={rename} />
          <Handle.ChangeMenuItem id={arc.resourceID(single.key)} />
        </>
      )}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={arcs.map(toResource)} />
      {single != null && (
        <>
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({ name: single.name, resourceID: arc.resourceID(single.key) })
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
