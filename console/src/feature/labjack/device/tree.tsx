// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access } from "@synnaxlabs/pluto";

import {
  HARDWARE,
  TYPED_ADAPTER,
  TYPED_HARDWARE,
} from "@/feature/labjack/device/hardware";
import { useDelete, useRename, useRetrieve } from "@/feature/labjack/device/queries";
import { ContextMenu } from "@/platform/context-menu";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const useDeleteDevice = Tree.createUseDelete({
  type: "LabJack device",
  useUpdate: useDelete,
  convertKey: String,
});

const useRenameDevice = Tree.createUseRename({
  useUpdate: useRename,
  resourceID: labjack.device.resourceID,
  convertKey: String,
});

const ConfigureMenuItem = Device.createConfigureMenuItem(TYPED_ADAPTER);

const ChangeIdentifierMenuItem = Device.createChangeIdentifierMenuItem({
  adapter: TYPED_ADAPTER,
  icon: "Logo.LabJack",
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => labjack.device.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const handleDelete = useDeleteDevice(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameDevice();
  const configure = Device.useConfigureModal();
  if (ids.length === 0) return null;
  return (
    <ContextMenu.Menu>
      {ids.length === 1 && (
        <>
          <ConfigureMenuItem
            {...props}
            onConfigure={(deviceKey) =>
              configure({ deviceKey, hardware: TYPED_HARDWARE })
            }
          />
          <ChangeIdentifierMenuItem {...props} />
          <Menu.Divider />
        </>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          shortcut={ContextMenu.RENAME_COMMAND}
        />
      )}
      {hasUpdatePermission && <Group.CreateFromSelectionItem {...props} />}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const Content = ({ resource, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { data: device } = useRetrieve({ key: resource.id.key });
  return (
    <Device.TreeItemContent
      {...rest}
      resource={resource}
      logo={HARDWARE.icon}
      deviceStatus={device?.status}
      location={device?.connection ?? ""}
      locationFormat={HARDWARE.location}
      renamable
    />
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameDevice,
  icon: <Icon.Logo.LabJack />,
  typeName: "LabJack device",
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { labjack_device: TreeItem } satisfies Tree.Items;

/** Lists the records that sit in a group. */
export const GROUP_MEMBER = Group.createMember(
  "labjack_device",
  (c) => c.labjack.devices,
);
