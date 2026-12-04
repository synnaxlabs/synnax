// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/device/Row.css";

import { mqtt, status } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree as PTree } from "@synnaxlabs/lyra/tree";
import { Access, Location, Status } from "@synnaxlabs/pluto";

import { useConnectModal } from "@/feature/mqtt/broker/Connect";
import { useDelete, useRename, useRetrieve } from "@/feature/mqtt/broker/queries";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Tree } from "@/platform/tree";

const useDeleteBroker = Tree.createUseDelete({
  type: "MQTT broker",
  useUpdate: useDelete,
  convertKey: String,
});

const useRenameBroker = Tree.createUseRename({
  useUpdate: useRename,
  resourceID: mqtt.broker.resourceID,
  convertKey: String,
});

const TreeContextMenu: Tree.ContextMenu = (props) => {
  const {
    selection: { ids },
  } = props;
  const resourceIDs = ids.map((id) => mqtt.broker.resourceID(id.key));
  const hasUpdatePermission = Access.useUpdateGranted(resourceIDs);
  const hasDeletePermission = Access.useDeleteGranted(resourceIDs);
  const handleDelete = useDeleteBroker(props);
  const resources = Tree.useResources(props.state, ids);
  const rename = useRenameBroker();
  const connect = useConnectModal();
  if (ids.length === 0) return null;
  return (
    <ContextMenu.Menu>
      {hasUpdatePermission && ids.length === 1 && (
        <Menu.Item
          itemKey="editConnection"
          onClick={() => void connect({ deviceKey: ids[0].key })}
        >
          <Icon.Edit />
          Edit connection
        </Menu.Item>
      )}
      {hasUpdatePermission && ids.length === 1 && (
        <ContextMenu.RenameItem
          onClick={() => rename(resources[0])}
          triggerIndicator={ContextMenu.RENAME_TRIGGER}
        />
      )}
      <Menu.Divider />
      <Tree.CopyContextMenuItem resources={resources} />
      <Menu.Divider />
      {hasDeletePermission && <ContextMenu.DeleteItem onClick={handleDelete} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

// Hides the scheme, as the MQTT device row does.
const LOCATION_FORMAT: Location.Format = {
  shape: "address",
  hiddenSchemes: ["mqtt://", "mqtts://"],
};

const Content = ({ resource, className, icon: _icon, ...rest }: Tree.ContentProps) => {
  const { itemKey } = rest;
  const { data: broker } = useRetrieve({ key: resource.id.key });
  const highlight = Tree.useHighlight();
  const address = broker?.address;
  const location =
    address == null
      ? ""
      : address.port == null
        ? address.host
        : `${address.host}:${address.port}`;
  return (
    <PTree.Item className={CSS.cls(className, CSS.B("device-tree-item"))} {...rest}>
      <Flex.Box x grow align="center" className={CSS.B("name-location")}>
        <span className={CSS.B("device-icon")}>
          <Icon.Logo.MQTT />
        </span>
        <Text.MaybeEditable
          id={List.itemNameID(itemKey)}
          className={CSS.B("name")}
          allowDoubleClick={false}
          value={resource.name}
          onChange
          overflow="fade"
          status={status.keepVariants(broker?.status?.variant, "disabled")}
          highlight={highlight}
        />
        <Tree.MatchGroup id={resource.id} />
        {location !== "" && (
          <Location.Location
            value={location}
            format={LOCATION_FORMAT}
            className={CSS.B("device-location")}
          />
        )}
      </Flex.Box>
      <Status.Indicator status={broker?.status} />
    </PTree.Item>
  );
};

const TreeItem = Tree.createItem({
  useRename: useRenameBroker,
  icon: <Icon.Logo.MQTT />,
  typeName: "MQTT broker",
  Content,
  ContextMenu: TreeContextMenu,
});

export const TREE_ITEMS = { mqtt_broker: TreeItem } satisfies Tree.Items;
