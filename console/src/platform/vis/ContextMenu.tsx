// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, resource } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, type Flux, Project, Synnax } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import type { FC, ReactElement, ReactNode } from "react";

import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Export } from "@/platform/export";
import { Link } from "@/platform/link";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { MoveToProject } from "@/platform/vis/MoveToProject";
import { Session } from "@/session";

/** A visualization, which belongs to a project or is global. */
type Visualization<K extends string> = record.KeyedNamed<K> & project.Member;

export interface ContextMenuProps<K extends string, R extends Visualization<K>> {
  /** The keys of the visualizations the menu acts on. */
  keys: K[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Edits the name of the visualization. Without it, Rename is absent. */
  onRename?: (record: R) => void;
  /** Items the surface adds after Rename, such as Group selection in a tree. */
  editMenuItems?: ReactNode;
  /** Items the surface adds among the copy and export items. */
  extraMenuItems?: ReactNode;
}

export interface CreateContextMenuParams<K extends string, R extends Visualization<K>> {
  /** The resource type of the visualization. */
  type: Project.VisualizationType;
  /** What the visualization is called in the delete prompt, such as "Line plot". */
  typeName: string;
  /** The icon of the delete prompt. Defaults to the one named by `typeName`. */
  icon?: string;
  resourceID: resource.CreateID<K>;
  retrieve: Tree.Retrieve;
  useResultMultiple: Flux.UseResult<{ keys: K[] }, R[]>;
  useDelete: Flux.UseUpdate<K | K[]>;
  /** Removes the window state of deleted visualizations, for a type that has some. */
  remove?: (payload: { keys: K[] }) => Session.Action;
}

/** Creates the menu of a visualization type, wherever a visualization of it shows. */
export const createContextMenu = <K extends string, R extends Visualization<K>>({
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
    editMenuItems,
    extraMenuItems,
  }: ContextMenuProps<K, R>): ReactElement => {
    const records = useResultMultiple({ keys }).data ?? [];
    const ids = resourceID(keys);
    const canUpdate = Access.useUpdateGranted(ids);
    const canDelete = Access.useDeleteGranted(ids);
    const { rename } = Tree.useMenuCommands();
    const dispatch = Session.useDispatch();
    const handleLink = Core.useCopyLinkToClipboard();
    const handleExport = Export.useResource();
    const client = Synnax.use();
    const handleError = Status.useErrorHandler();
    const confirm = Modals.useConfirmDelete({ type: typeName, icon });
    const { update: handleDelete } = useDelete({
      beforeUpdate: async () => {
        if (!(await confirm(records))) return false;
        if (remove != null) dispatch(remove({ keys }));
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
    const first = records[0].project;
    const current = records.every((r) => r.project === first) ? first : undefined;
    const handleMove = (to: project.Key) =>
      handleError(async () => {
        if (client == null) return;
        await client.batch.send(
          Project.VISUALIZATIONS[type](client).setProjectRequest(keys, to),
        );
      }, "Failed to move to project");
    return (
      <Base.Menu>
        {primaryMenuItems}
        <Menu.Divider />
        {canUpdate && (
          <>
            {single != null && onRename != null && (
              <Base.RenameItem onClick={() => onRename(single)} shortcut={rename} />
            )}
            {editMenuItems}
            <MoveToProject current={current} onMove={handleMove} />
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
