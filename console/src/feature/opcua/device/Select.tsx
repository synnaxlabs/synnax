// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NETWORK } from "@/feature/opcua/device/network";
import { MAKE } from "@/feature/opcua/device/types";
import { useConnectModal as useLegacyConnectModal } from "@/feature/opcua/device/useConnectModal";
import { Server } from "@/feature/opcua/server";
import { FLAGS } from "@/flags";
import { Device as PlatformDevice } from "@/platform/device";

const EMPTY_CONTENT = "No OPC UA servers connected";

const SOURCE = FLAGS.typedOPCUAServers ? Server.TYPED_SOURCE : undefined;
/**
 * Opens the form that connects a server, or edits the server with the key. Opens the
 * typed connect form when `typedOPCUAServers` is on.
 */
export const useConfigure = FLAGS.typedOPCUAServers
  ? Server.useConnectModal
  : useLegacyConnectModal;

const useConnect = (): PlatformDevice.SelectConnect => {
  const openConnect = useConfigure();
  return { title: NETWORK.title, open: () => openConnect() };
};

// The empty state lists and retrieves the generic device table, so it connects a legacy
// device until it can take a typed source.
const useLegacyConnect = (): PlatformDevice.SelectConnect => {
  const openConnect = useLegacyConnectModal();
  return { title: NETWORK.title, open: () => openConnect() };
};

export const useNoneSelected = (): PlatformDevice.NoneSelectedParams => ({
  make: MAKE,
  emptyContent: EMPTY_CONTENT,
  connect: useLegacyConnect(),
});

export const Select = () => {
  const openConnect = useConfigure();
  const connect = useConnect();
  return (
    <PlatformDevice.Select
      source={SOURCE}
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
