// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/task/Toolbar.css";

import { arc, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import { Access, Arc, Task } from "@synnaxlabs/pluto";
import { useState } from "react";

import { ArcItem } from "@/feature/task/ArcItem";
import { ContextMenu } from "@/feature/task/ContextMenu";
import { DataSaving } from "@/feature/task/dataSaving";
import { useOpenSelector } from "@/feature/task/Selector";
import { useCommand } from "@/feature/task/useCommand";
import { Connection } from "@/platform/connection";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Framer } from "@/platform/framer";
import type { Nav } from "@/platform/nav";
import { Panel } from "@/platform/panel";
import { Task as PlatformTask } from "@/platform/task";
import { Toolbar } from "@/platform/toolbar";

const EmptyContent = () => {
  const openSelector = useOpenSelector();
  const hasCreatePermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  return (
    <Empty.Action
      message="No tasks"
      action={hasCreatePermission ? "Create task" : undefined}
      onClick={() => openSelector()}
    />
  );
};

const INITIAL_QUERY: Task.ListQuery = {
  where: { internal: { eq: false } },
};

const filter = (task: task.Task) => !task.internal;

const Content = () => {
  const [selected, setSelected] = useState<task.Key[]>([]);
  const menuProps = Menu.useContextMenu();
  const openResource = Panel.useOpenResource();
  const openSelector = useOpenSelector();
  const hasCreatePermission = Access.useCreateGranted(task.TYPE_RESOURCE_ID);
  const { data, getItem, subscribe, more, answered } = Task.useList({
    query: INITIAL_QUERY,
    filter,
    pageSize: 1000,
  });

  const { update: rename } = Task.useRename();
  const sendCommand = useCommand();
  const setDataSaving = DataSaving.useSet();
  const handleEdit = (key: task.Key) => openResource({ id: task.resourceID(key) });
  const { update: renameArc } = Arc.useRename();
  const handleEditArc = (key: arc.Key) => openResource({ id: arc.resourceID(key) });
  // The row of an Arc edits the name of the Arc.
  const handleRename = (tsk: task.Task) =>
    Text.edit(`text-${arc.task.arcKeyOf(tsk) ?? tsk.key}`);
  const contextMenu: NonNullable<Menu.ContextMenuProps["menu"]> = ({ keys }) => (
    <ContextMenu keys={keys} onRename={handleRename} />
  );
  const handleListItemStopStart = (command: PlatformTask.Command, key: task.Key) =>
    sendCommand(getItem([key]), command);
  return (
    <Menu.ContextMenu menu={contextMenu} {...menuProps}>
      <Toolbar.Content className={CSS.cls(CSS.B("task-toolbar"), menuProps.className)}>
        <Toolbar.Header>
          <Toolbar.Title>
            <Icon.Task />
            Tasks
          </Toolbar.Title>
          {hasCreatePermission && (
            <Toolbar.Actions>
              <Toolbar.CreateAction
                tooltip="Create task"
                onClick={() => openSelector()}
              />
            </Toolbar.Actions>
          )}
        </Toolbar.Header>
        <Toolbar.Body>
          <Select.Frame
            multiple
            data={data}
            getItem={getItem}
            subscribe={subscribe}
            value={selected}
            onChange={setSelected}
            onFetchMore={more}
            replaceOnSingle
          >
            <List.Scroll full="y" onContextMenu={menuProps.open}>
              <List.Items<task.Key, task.Task>
                emptyContent={answered && <EmptyContent />}
              >
                {({ key, ...p }) => (
                  <ListItem
                    key={key}
                    {...p}
                    onStopStart={handleListItemStopStart}
                    onSetDataSaving={(params) => void setDataSaving(params)}
                    onRename={rename}
                    onEdit={handleEdit}
                    onRenameArc={renameArc}
                    onEditArc={handleEditArc}
                  />
                )}
              </List.Items>
            </List.Scroll>
          </Select.Frame>
        </Toolbar.Body>
      </Toolbar.Content>
    </Menu.ContextMenu>
  );
};

export const TOOLBAR: Nav.Toolbar = {
  key: "task",
  icon: <Icon.Task />,
  content: <Content />,
  keys: ["Alt+T"],
  tooltip: "Tasks",
  name: "tasks",
  initialSize: 300,
  sizeBounds: { lower: 225, upper: 400 },
  useVisible: () => Access.useRetrieveGranted(task.TYPE_RESOURCE_ID),
};

interface ListItemProps extends TaskListItemProps {
  onRenameArc: (params: { key: arc.Key; name: string }) => void;
  onEditArc: (key: arc.Key) => void;
}

const ListItem = ({
  onStopStart,
  onSetDataSaving,
  onRename,
  onEdit,
  onRenameArc,
  onEditArc,
  ...rest
}: ListItemProps) => {
  const tsk = List.useItem<task.Key, task.Task>(rest.itemKey);
  const arcKey = tsk == null ? undefined : arc.task.arcKeyOf(tsk);
  if (arcKey != null)
    return (
      <ArcItem {...rest} arcKey={arcKey} onRename={onRenameArc} onEdit={onEditArc} />
    );
  return (
    <TaskListItem
      {...rest}
      onStopStart={onStopStart}
      onSetDataSaving={onSetDataSaving}
      onRename={onRename}
      onEdit={onEdit}
    />
  );
};

const TASK_FACTS = ["Task"];

interface TaskListItemProps extends List.ItemProps<task.Key> {
  onStopStart: (command: PlatformTask.Command, key: task.Key) => void;
  onSetDataSaving: (params: DataSaving.SetParams) => void;
  onRename: (params: { key: task.Key; name: string }) => void;
  onEdit: (key: task.Key) => void;
}

const TaskListItem = ({
  onStopStart,
  onSetDataSaving,
  onRename,
  onEdit,
  ...rest
}: TaskListItemProps) => {
  const { itemKey } = rest;
  const { getIcon, parseType } = PlatformTask.useRegistry();
  const task_ = List.useItem<task.Key, task.Task>(itemKey);
  const hasUpdatePermission = Access.useUpdateGranted(task.resourceID(itemKey));
  const canControl = Framer.useCanCommand();
  const details = task_?.status?.details;
  const knownStatus = Connection.useKnownStatus(task_?.status);
  let variant = knownStatus?.variant;
  const icon = getIcon(task_?.type ?? "");
  const isRunning = details?.running === true;
  // A deploy of a running task leaves Stop enabled, which cancels the deploy.
  const isDeploying = PlatformTask.useDeploys().isActive(itemKey) && !isRunning;
  const isLoading = task_?.status?.variant === "loading" || isDeploying;
  const isDrifted = task_ != null && task.drifted(task_.payload);
  const config = task_?.config;
  const dataSaving =
    config != null && typeof config === "object" && "dataSavingDisabled" in config
      ? config.dataSavingDisabled !== true
      : null;
  const isSaving =
    isRunning && knownStatus === task_?.status && dataSaving === true && !isDrifted;
  if (!isRunning && variant === "success") variant = "info";
  const handleStartStopClick = () => onStopStart(isRunning ? "stop" : "start", itemKey);
  const handleDataSavingClick = () =>
    onSetDataSaving({ keys: [itemKey], dataSaving: dataSaving !== true });
  const handleRename = (name: string) => onRename({ key: itemKey, name });
  const handleDoubleClick = () => onEdit(itemKey);
  const dragProps = Panel.useDrag(
    task.resourceID(itemKey),
    <Haul.Preview icon={icon} name={task_?.name ?? ""} facts={TASK_FACTS} />,
  );
  return (
    <Select.Item
      {...rest}
      onDoubleClick={handleDoubleClick}
      {...dragProps}
      justify="between"
      align="center"
    >
      <Flex.Box y gap="small" grow className={CSS.BE("task", "metadata")}>
        <Flex.Box x align="center" gap="small">
          <Status.Indicator
            variant={variant}
            className={CSS.BE("task", "status-indicator")}
          />
          <Flex.Box x className={CSS.BE("task", "title")} align="center">
            {icon}
            <Text.MaybeEditable
              id={`text-${itemKey}`}
              value={task_?.name ?? ""}
              onChange={hasUpdatePermission ? handleRename : undefined}
              allowDoubleClick={false}
              overflow="fade"
              weight={500}
            />
            {isDrifted && (
              <Tooltip.Dialog>
                <Text.Text level="small">Configuration changed since deploy</Text.Text>
                <Text.Text level="small" status="warning">
                  <Icon.Refresh />
                </Text.Text>
              </Tooltip.Dialog>
            )}
          </Flex.Box>
        </Flex.Box>
        <Text.Text level="tiny" color={8}>
          {parseType(task_?.type ?? "")}
        </Text.Text>
      </Flex.Box>
      {dataSaving != null && (
        <Button.Button
          variant="text"
          size="small"
          className={CSS.cls(
            CSS.BE("task", "data-saving"),
            isSaving && CSS.BEM("task", "data-saving", "active"),
          )}
          textColor={
            dataSaving ? "var(--pluto-primary-z)" : "var(--pluto-text-disabled)"
          }
          preventClick={!hasUpdatePermission}
          onClick={handleDataSavingClick}
          onDoubleClick={stopPropagation}
          tooltip={`Data saving ${dataSaving ? "enabled" : "disabled"}${
            hasUpdatePermission
              ? `. Click to ${dataSaving ? "disable" : "enable"}.`
              : ""
          }`}
        >
          {dataSaving ? <Icon.Database /> : <Icon.DatabaseOff />}
        </Button.Button>
      )}
      {canControl && (
        <Button.Button
          variant="outlined"
          size="small"
          status={isLoading ? "loading" : isRunning ? "error" : undefined}
          onClick={handleStartStopClick}
          onDoubleClick={stopPropagation}
          tooltip={`${isRunning ? "Stop" : "Start"} ${task_?.name ?? ""}`}
        >
          {isRunning ? <Icon.Stop /> : <Icon.Play />}
        </Button.Button>
      )}
    </Select.Item>
  );
};
