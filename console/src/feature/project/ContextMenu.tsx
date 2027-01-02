// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  imex,
  lineplot,
  log,
  project,
  schematic,
  table,
  video,
} from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import {
  Access,
  LinePlot as PLinePlot,
  Log as PLog,
  Project,
  Schematic as PSchematic,
  Table as PTable,
  Video as PVideo,
} from "@synnaxlabs/pluto";
import { array } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { Export } from "@/platform/export";
import { Handle } from "@/platform/handle";
import { Import } from "@/platform/import";
import { LinePlot } from "@/platform/lineplot";
import { Link } from "@/platform/link";
import { Log } from "@/platform/log";
import { Modals } from "@/platform/modals";
import { Retention } from "@/platform/retention";
import { Schematic } from "@/platform/schematic";
import { Table } from "@/platform/table";
import { Tree } from "@/platform/tree";
import { Video } from "@/platform/video";
import { Session } from "@/session";

export interface ContextMenuProps {
  /** The keys of the projects the menu acts on. */
  keys: project.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Edits the name of the project. Without it, Rename is absent. */
  onRename?: (record: project.Project) => void;
  /** Items the surface adds among the copy and export items. */
  extraMenuItems?: ReactNode;
}

const toResource = Tree.toResource("project");

const retrieve: Tree.Retrieve = async (client, key) =>
  await client.projects.retrieve({ key });

/** The menu for projects, wherever a project shows. */
export const ContextMenu = ({
  keys,
  primaryMenuItems,
  onRename,
  extraMenuItems,
}: ContextMenuProps): ReactElement => {
  const projects = Project.useResultMultiple({ keys }).data ?? [];
  const ids = project.resourceID(keys);
  const canUpdate = Access.useUpdateGranted(ids);
  const canDelete = Access.useDeleteGranted(ids);
  const { rename } = Tree.useMenuCommands();
  const canCreateLinePlot = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  const canCreateLog = Access.useCreateGranted(log.TYPE_RESOURCE_ID);
  const canCreateTable = Access.useCreateGranted(table.TYPE_RESOURCE_ID);
  const canCreateSchematic = Access.useCreateGranted(schematic.TYPE_RESOURCE_ID);
  const canCreateVideo = Access.useCreateGranted(video.TYPE_RESOURCE_ID);
  const createPlot = LinePlot.useCreate();
  const createLog = Log.useCreate();
  const createTable = Table.useCreate();
  const createSchematic = Schematic.useCreate();
  const createVideo = Video.useCreate();
  const importComponent = Import.use();
  const handleLink = Core.useCopyLinkToClipboard();
  const handleExport = Export.use();
  const store = Session.useStore();
  const openKey = Session.Project.useSelectOptionalSelected();
  const confirm = Modals.useConfirmDelete({ type: "Project" });
  const { update: handleDelete } = Project.useDelete({
    beforeUpdate: async () => await confirm(projects),
    afterSuccess: ({ data }) => {
      const activeKey = Session.Project.selectOptionalSelected(store.getState());
      const active = array.toArray(data).find((k) => k === activeKey);
      if (active == null) return;
      store.dispatch(Session.Project.clearSelected());
      store.dispatch(Session.Panel.reset());
    },
  });
  // A click on empty space, or projects that still load, leave nothing to act on.
  if (projects.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = projects.length === 1 ? projects[0] : null;
  return (
    <Base.Menu>
      {primaryMenuItems}
      <Menu.Divider />
      {canUpdate && single != null && onRename != null && (
        <>
          <Base.RenameItem onClick={() => onRename(single)} shortcut={rename} />
          <Handle.ChangeMenuItem id={project.resourceID(single.key)} />
        </>
      )}
      <Menu.Divider />
      {single != null && (
        <>
          {/* A create opens its tab in the open project. */}
          {single.key === openKey && (
            <>
              {canCreateLinePlot && (
                <Menu.Item itemKey="createPlot" onClick={() => createPlot()}>
                  <PLinePlot.CreateIcon />
                  Create line plot
                </Menu.Item>
              )}
              {canCreateLog && (
                <Menu.Item itemKey="createLog" onClick={() => createLog()}>
                  <PLog.CreateIcon />
                  Create log
                </Menu.Item>
              )}
              {canCreateTable && (
                <Menu.Item itemKey="createTable" onClick={() => createTable()}>
                  <PTable.CreateIcon />
                  Create table
                </Menu.Item>
              )}
              {canCreateSchematic && (
                <Menu.Item itemKey="createSchematic" onClick={() => createSchematic()}>
                  <PSchematic.CreateIcon />
                  Create schematic
                </Menu.Item>
              )}
              {canCreateVideo && (
                <Menu.Item itemKey="createVideo" onClick={() => createVideo()}>
                  <PVideo.CreateIcon />
                  Create video
                </Menu.Item>
              )}
            </>
          )}
          <Menu.Divider />
          {canUpdate && (
            <Menu.Item itemKey="import" onClick={() => importComponent(single.key)}>
              <Icon.Import />
              Import components
            </Menu.Item>
          )}
        </>
      )}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={projects.map(toResource)} />
      {single != null && (
        <>
          <Export.ContextMenuItem
            onClick={() =>
              handleExport({
                source: (client) =>
                  client.projects.export(single.key, imex.JSON_OPTIONS),
                name: single.name,
                extension: "zip",
              })
            }
          />
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({
                name: single.name,
                resourceID: project.resourceID(single.key),
              })
            }
          />
          <Tree.CopyJSONContextMenuItem
            resource={toResource(single)}
            retrieve={retrieve}
          />
        </>
      )}
      {extraMenuItems}
      {single != null && (
        <Retention.RuleMenuItem
          id={project.resourceID(single.key)}
          name={single.name}
        />
      )}
      <Menu.Divider />
      {canDelete && <Base.DeleteItem onClick={() => handleDelete(keys)} />}
      <Menu.Divider />
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};
