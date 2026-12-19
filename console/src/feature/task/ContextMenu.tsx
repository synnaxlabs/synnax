// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/task/ContextMenu.css";

import { arc, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Task } from "@synnaxlabs/pluto";
import { binary } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { DataSaving } from "@/feature/task/dataSaving";
import { useCommand } from "@/feature/task/useCommand";
import { useDelete } from "@/feature/task/useDelete";
import { Arc as PlatformArc } from "@/platform/arc";
import { ContextMenu as Base } from "@/platform/context-menu";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import { Framer } from "@/platform/framer";
import { Link } from "@/platform/link";
import { Panel } from "@/platform/panel";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

/** An item of the task menu that a surface can replace with its own. */
export type MenuItemKey = "edit" | "plot";

export interface ContextMenuProps {
  /** The keys of the tasks the menu acts on. */
  keys: task.Key[];
  /** Items the surface puts first, such as the actions of a search result. */
  primaryMenuItems?: ReactNode;
  /** Items the menu leaves out because the primary items of the surface do the same. */
  replacedItems?: readonly MenuItemKey[];
  /** Edits the name of the task or of its Arc. Without it, Rename is absent. */
  onRename?: (record: task.Task) => void;
  /** Items the surface adds among the export and link items. */
  extraMenuItems?: ReactNode;
}

const hasDataSaving = (
  config: unknown,
): config is { dataSavingDisabled: boolean | undefined } =>
  config != null && typeof config === "object" && "dataSavingDisabled" in config;

const NO_ITEMS: readonly MenuItemKey[] = [];

const toResource = Tree.toResource("task");

const retrieve: Tree.Retrieve = async (client, key) =>
  (await client.tasks.retrieve({ key })).payload;

const isArcItem = (key: MenuItemKey): key is PlatformArc.MenuItemKey => key === "edit";

/**
 * The menu for tasks, wherever a task shows. When every task runs an Arc, it is the
 * menu of those Arcs.
 */
export const ContextMenu = (props: ContextMenuProps): ReactElement => {
  const { keys, onRename, replacedItems = NO_ITEMS } = props;
  const tasks =
    Task.useResultMultiple(keys.length > 0 ? { where: { key: { in: keys } } } : null)
      .data ?? [];
  const arcKeys = tasks.map(arc.task.arcKeyOf).filter((key) => key != null);
  if (arcKeys.length > 0 && arcKeys.length === tasks.length) {
    const renameArc =
      onRename == null
        ? undefined
        : ({ key }: arc.Arc) => {
            const tsk = tasks.find((t) => arc.task.arcKeyOf(t) === key);
            if (tsk != null) onRename(tsk);
          };
    return (
      <PlatformArc.ContextMenu
        {...props}
        keys={arcKeys}
        onRename={renameArc}
        replacedItems={replacedItems.filter(isArcItem)}
      />
    );
  }
  return <TaskMenu {...props} tasks={tasks} replacedItems={replacedItems} />;
};

interface TaskMenuProps extends ContextMenuProps {
  tasks: task.Task[];
  replacedItems: readonly MenuItemKey[];
}

const TaskMenu = ({
  keys,
  tasks,
  primaryMenuItems,
  replacedItems,
  onRename,
  extraMenuItems,
}: TaskMenuProps): ReactElement => {
  const plot = PlatformTask.usePlot();
  const { getPlotChannels } = PlatformTask.useRegistry();
  const ids = task.resourceID(keys);
  // Deleting the task of an Arc deletes the Arc.
  const arcIDs = arc.resourceID(tasks.map(arc.task.arcKeyOf).filter((k) => k != null));
  const canDelete = Access.useDeleteGranted([...ids, ...arcIDs]);
  const canUpdate = Access.useUpdateGranted(ids);
  const canControl = Framer.useCanCommand();
  const sendCommand = useCommand();
  const handleDelete = useDelete();
  const { update: setDataSaving } = DataSaving.useSet();
  const openTab = Panel.useOpenTab();
  const handleLink = Core.useCopyLinkToClipboard();
  const handleExport = Export.useResource();
  // A click on empty space, or tasks that still load, leave nothing to act on.
  if (tasks.length === 0)
    return (
      <Base.Menu>
        <Base.ReloadConsoleItem />
      </Base.Menu>
    );
  const single = tasks.length === 1 ? tasks[0] : null;
  const plotTasks = tasks.flatMap(({ key, name, type, config }) => {
    const plotChannels = getPlotChannels(type);
    return plotChannels == null ? [] : [{ key, name, config, plotChannels }];
  });
  const canStart = tasks.some(({ status }) => status?.details.running === false);
  const canStop = tasks.some(({ status }) => status?.details.running === true);
  const redeploy = tasks.filter(
    (t) => t.status?.details.running === true && task.drifted(t.payload),
  );
  // Only tasks whose config has a dataSavingDisabled field, mostly read tasks, take
  // these items.
  const dataSavingConfigs = tasks.map(({ config }) => config).filter(hasDataSaving);
  const canEnableDataSaving = dataSavingConfigs.some(
    ({ dataSavingDisabled }) => dataSavingDisabled === true,
  );
  const canDisableDataSaving = dataSavingConfigs.some(
    ({ dataSavingDisabled }) => dataSavingDisabled === false,
  );
  const setEachDataSaving = (dataSaving: boolean) =>
    keys.forEach((key) => setDataSaving({ key, dataSaving }));
  return (
    <Base.Menu>
      {primaryMenuItems}
      <Menu.Divider />
      {canControl && (
        <>
          {canStart && (
            <Menu.Item itemKey="start" onClick={() => sendCommand(tasks, "start")}>
              <Icon.Play />
              Start
            </Menu.Item>
          )}
          {canStop && (
            <Menu.Item itemKey="stop" onClick={() => sendCommand(tasks, "stop")}>
              <Icon.Stop />
              Stop
            </Menu.Item>
          )}
          {redeploy.length > 0 && (
            <Menu.Item
              className={CSS.BE("task", "redeploy-item")}
              itemKey="redeploy"
              onClick={() => sendCommand(redeploy, "start")}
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
          onClick={() =>
            openTab({ variant: "resource", resource: task.resourceID(single.key) })
          }
        >
          <Icon.Edit />
          Edit configuration
        </Menu.Item>
      )}
      {canUpdate && single != null && onRename != null && (
        <Base.RenameItem onClick={() => onRename(single)} />
      )}
      <Menu.Divider />
      {canUpdate && (
        <>
          {canEnableDataSaving && (
            <Menu.Item
              itemKey="enableDataSaving"
              onClick={() => setEachDataSaving(true)}
            >
              <Icon.Save />
              Enable data saving
            </Menu.Item>
          )}
          {canDisableDataSaving && (
            <Menu.Item
              itemKey="disableDataSaving"
              onClick={() => setEachDataSaving(false)}
            >
              <Icon.Disable />
              Disable data saving
            </Menu.Item>
          )}
        </>
      )}
      {plotTasks.length > 0 && !replacedItems.includes("plot") && (
        <Menu.Item itemKey="plot" onClick={() => plot(plotTasks)}>
          <Icon.LinePlot />
          Plot
        </Menu.Item>
      )}
      <Menu.Divider />
      {single != null && (
        <>
          <Export.ContextMenuItem
            onClick={() => handleExport(task.resourceID(single.key))}
          />
          <Link.CopyContextMenuItem
            onClick={() =>
              handleLink({ name: single.name, resourceID: task.resourceID(single.key) })
            }
          />
          <Tree.CopyJSONContextMenuItem
            resource={toResource(single)}
            retrieve={retrieve}
          />
          <Menu.CopyItem
            itemKey="copyConfig"
            text={() => binary.JSON_CODEC.encodeString(single.config)}
            successMessage={{
              message: "Copied JSON configuration to clipboard",
              name: single.name,
            }}
          >
            <Icon.JSON />
            Copy configuration as JSON
          </Menu.CopyItem>
        </>
      )}
      {extraMenuItems}
      <Menu.Divider />
      {canDelete && <Base.DeleteItem onClick={() => handleDelete(tasks)} />}
      <Menu.Divider />
      <Base.ReloadConsoleItem />
    </Base.Menu>
  );
};
