// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Rack as PRack } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useCreateGranted, useRetrieveGranted } from "@/feature/device/access";
import { useConnectModal } from "@/feature/device/Connect";
import { useSearch } from "@/feature/device/search";
import { listTreeRoot } from "@/feature/device/tree";
import { Empty } from "@/platform/empty";
import type { Nav } from "@/platform/nav";
import { Rack } from "@/platform/rack";
import { Toolbar } from "@/platform/toolbar";
import { Tree } from "@/platform/tree";

/** The root of the device tree, whose groups have the "device" scope. */
const TREE_ROOT: resource.ID = { type: "device", key: "" };

const Content = (): ReactElement => {
  const openConnect = useConnectModal();
  const canCreate = useCreateGranted();
  const canCreateRack = Access.useCreateGranted(rack.TYPE_RESOURCE_ID);
  const openCreateRack = Rack.useCreateModal();
  const search = useSearch(TREE_ROOT);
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
        <Tree.Tree
          root={TREE_ROOT}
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
  useVisible: useRetrieveGranted,
};
