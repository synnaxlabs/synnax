// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type Synnax } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Rack as PRack } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useConnectModal } from "@/feature/device/Connect";
import { useSearch } from "@/feature/device/search";
import { Channel } from "@/platform/channel";
import { Device } from "@/platform/device";
import { Empty } from "@/platform/empty";
import type { Nav } from "@/platform/nav";
import { Rack } from "@/platform/rack";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";

/** Lists the top level of the device tree: its groups and the racks in no group. */
const listTreeRoot = (client: Synnax): Tree.Source[] => [
  Tree.createSource(
    client.groups,
    { scope: "device", nested: false },
    Tree.toResource("group"),
  ),
  Tree.createSource(client.racks, { where: { grouped: false } }, (r: rack.Rack) =>
    Tree.toResource("rack")(r.payload),
  ),
];

const Content = (): ReactElement => {
  const openConnect = useConnectModal();
  const canCreate = Access.useCreateGranted(Device.SCOPE_RESOURCE_ID);
  const canCreateRack = Access.useCreateGranted(rack.TYPE_RESOURCE_ID);
  const openCreateRack = Rack.useCreateModal();
  const search = useSearch(Device.SCOPE_RESOURCE_ID);
  return (
    <Toolbar.Content>
      <Toolbar.Header>
        {search.open ? (
          <Tree.SearchField search={search} />
        ) : (
          <>
            <Toolbar.Title>
              <Icon.Device />
              Devices
            </Toolbar.Title>
            <Toolbar.Actions>
              <Tree.SearchAction search={search} />
              {canCreateRack && (
                <Toolbar.CreateAction
                  tooltip="Create Driver"
                  onClick={() => openCreateRack()}
                >
                  <PRack.CreateIcon />
                </Toolbar.CreateAction>
              )}
              {canCreate && (
                <Toolbar.CreateAction
                  tooltip="Connect device"
                  onClick={() => openConnect()}
                />
              )}
            </Toolbar.Actions>
          </>
        )}
      </Toolbar.Header>
      <Toolbar.Body>
        {/* A toolbar that closes unmounts its content. */}
        <Channel.Values visible>
          <Tree.Tree
            root={Device.SCOPE_RESOURCE_ID}
            listRoot={listTreeRoot}
            emptyContent={
              <Empty.Action
                message="No devices"
                action={canCreate ? "Connect device" : undefined}
                onClick={() => openConnect()}
              />
            }
            search={search}
          />
        </Channel.Values>
      </Toolbar.Body>
    </Toolbar.Content>
  );
};

export const TOOLBAR: Nav.Toolbar = {
  key: "device",
  icon: <Icon.Device />,
  content: <Content />,
  tooltip: "Devices",
  name: "devices",
  initialSize: 300,
  sizeBounds: { lower: 175, upper: 600 },
  keys: ["D"],
  useVisible: () => Access.useRetrieveGranted(Device.SCOPE_RESOURCE_ID),
};
