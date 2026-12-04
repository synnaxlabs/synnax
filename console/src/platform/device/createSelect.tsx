// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device } from "@synnaxlabs/client";

import type { NoneSelectedParams } from "@/platform/device/Empty";
import type { Network } from "@/platform/device/integration";
import { Select, type SelectConnect } from "@/platform/device/Select";
import type { ConnectParams } from "@/platform/device/types";
import type { Modals } from "@/platform/modals";

export interface CreateSelectArgs {
  network: Network;
  /** The text a select shows when no device of the network is connected. */
  emptyContent: string;
  /** The hook that createConnectModal returned for the network. */
  useConnectModal: Modals.PromptHook<ConnectParams, device.Key>;
}

/**
 * Returns the select of a network integration and the hook that gives its empty state
 * the same connect action.
 */
export const createSelect = ({
  network,
  emptyContent,
  useConnectModal,
}: CreateSelectArgs) => {
  const useConnect = (): SelectConnect => {
    const openConnect = useConnectModal();
    return { title: network.title, open: () => openConnect() };
  };
  const useNoneSelected = (): NoneSelectedParams => ({
    make: network.make,
    emptyContent,
    connect: useConnect(),
  });
  const NetworkSelect = () => {
    const openConnect = useConnectModal();
    const connect = useConnect();
    return (
      <Select
        onConfigure={(deviceKey) => void openConnect({ deviceKey })}
        emptyContent={emptyContent}
        label={network.title}
        make={network.make}
        icon={network.icon}
        locationFormat={network.location}
        connect={connect}
        statusHidden={network.connectionless}
      />
    );
  };
  return { Select: NetworkSelect, useNoneSelected };
};
