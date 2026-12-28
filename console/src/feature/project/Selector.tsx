// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/project/Selector.css";

import { project, UnexpectedError } from "@synnaxlabs/client";
import { Avatar } from "@synnaxlabs/lyra/avatar";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Project } from "@synnaxlabs/pluto";
import { type MouseEvent, type ReactElement, useState } from "react";

import { ContextMenu } from "@/feature/project/ContextMenu";
import { CSS } from "@/platform/css";
import { Project as PlatformProject } from "@/platform/project";
import { Session } from "@/session";

/* A click inside an active rename would bubble to the row, selecting the
   project and closing the dialog mid-edit. */
const stopClicksWhileEditing = (e: MouseEvent<HTMLDivElement>): void => {
  if ((e.target as HTMLElement).isContentEditable) e.stopPropagation();
};

const ListItem = (props: List.ItemProps<project.Key>): ReactElement | null => {
  const { itemKey } = props;
  const proj = List.useItem<project.Key, project.Project>(itemKey);
  const { update: rename } = Project.useRename();
  // In a list of several Cores, the key of an item also names its Core.
  const key = proj?.key ?? itemKey;
  const canRename = Access.useUpdateGranted(project.resourceID(key));
  const handleRename = (name: string) => rename({ key, name });
  if (proj == null) return null;
  return (
    <Select.Item
      {...props}
      className={Menu.CONTEXT_TARGET}
      data-menu-key={itemKey}
      onClickCapture={stopClicksWhileEditing}
    >
      <Avatar.Avatar name={proj.name} size="small" />
      <Text.MaybeEditable
        id={PCSS.B(`project-${key}`)}
        value={proj.name}
        onChange={canRename ? handleRename : undefined}
        allowDoubleClick={false}
        className={CSS.BE("project", "name")}
        overflow="fade"
      />
    </Select.Item>
  );
};

export const listItem = Component.renderProp(ListItem);

const renameInList = ({ key }: project.Project): void =>
  Text.edit(PCSS.B(`project-${key}`));

/** The project menu for a list of projects, which renames a project in its line. */
const ListContextMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => (
  <ContextMenu keys={keys} onRename={renameInList} />
);

export const listContextMenu = Component.renderProp(ListContextMenu);

// getItem is a snapshot read, so the trigger would keep a stale name after a rename.
// useItem subscribes to the list instead.
export const TriggerAvatar = ({
  itemKey,
}: {
  itemKey: project.Key;
}): ReactElement | null => {
  const proj = List.useItem<project.Key, project.Project>(itemKey);
  if (proj == null) return null;
  return <Avatar.Avatar name={proj.name} />;
};

export const Selector = (): ReactElement | null => {
  const dispatch = Session.useDispatch();
  const activeKey = Session.Project.useSelectSelected();
  const openCreate = PlatformProject.useCreateModal();
  const [dialogVisible, setDialogVisible] = useState(false);
  const { data, getItem, subscribe, more, search } = Flux.useList(
    (client) => client.projects,
    { name: "projects", pageSize: 20 },
  );
  const hasCreatePermission = Access.useCreateGranted(project.TYPE_RESOURCE_ID);
  const handleChange = (key: project.Key | null) => {
    if (key == null) return;
    const proj = getItem(key);
    if (proj == null) throw new UnexpectedError(`Project ${key} not found`);
    dispatch(Session.Project.select(proj.key));
    setDialogVisible(false);
  };
  const handleCreate = () => {
    setDialogVisible(false);
    openCreate();
  };
  const hasRetrievePermission = Access.useRetrieveGranted(project.TYPE_RESOURCE_ID);
  const menuProps = Menu.useContextMenu();
  if (!hasRetrievePermission) return null;
  return (
    <Menu.ContextMenu menu={listContextMenu} {...menuProps}>
      <Dialog.Frame visible={dialogVisible} onVisibleChange={setDialogVisible}>
        <Select.Frame
          data={data}
          value={activeKey}
          onChange={handleChange}
          getItem={getItem}
          subscribe={subscribe}
          onFetchMore={more}
        >
          <Dialog.Trigger
            size="large"
            variant="text"
            className={CSS.BE("project-selector", "trigger")}
            hideCaret
          >
            <TriggerAvatar itemKey={activeKey} />
          </Dialog.Trigger>
          <Select.Dialog
            className={CSS.B("project-selector-dialog")}
            onContextMenu={menuProps.open}
          >
            <Select.Body<project.Key>
              resourceName="project"
              onSearch={search}
              footer={
                hasCreatePermission && (
                  <Button.CreateListItem size="small" onClick={handleCreate}>
                    New project
                  </Button.CreateListItem>
                )
              }
            >
              {listItem}
            </Select.Body>
          </Select.Dialog>
        </Select.Frame>
      </Dialog.Frame>
    </Menu.ContextMenu>
  );
};
