// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";

import { NETWORK } from "@/feature/opcua/device/network";
import { MAKE } from "@/feature/opcua/device/types";
import { Server } from "@/feature/opcua/server";
import { Device as PlatformDevice } from "@/platform/device";

const EMPTY_CONTENT = "No OPC UA servers connected";

/** Opens the form that connects a server, or edits the server with the key. */
export const useConfigure = Server.useConnectModal;

const useConnect = (): PlatformDevice.SelectConnect => {
  const openConnect = useConfigure();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: opcua.server.TYPE_RESOURCE_ID,
  };
};

export const useNoneSelected = (): PlatformDevice.NoneSelectedParams => ({
  make: MAKE,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: Server.TYPED_NONE_SELECTED_SOURCE,
});

export const Select = () => {
  const openConnect = useConfigure();
  const connect = useConnect();
  return (
    <PlatformDevice.Select
      source={Server.TYPED_SOURCE}
      onConfigure={(deviceKey) => void openConnect({ deviceKey })}
      emptyContent={EMPTY_CONTENT}
      label="OPC UA server"
      make={MAKE}
      icon={NETWORK.icon}
      locationFormat={NETWORK.location}
      connect={connect}
    />
  );
};
