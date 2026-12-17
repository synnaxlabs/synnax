// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { modbus } from "@synnaxlabs/client";

import { NETWORK, useConnectModal } from "@/feature/modbus/server/Connect";
import { TYPED_SOURCE } from "@/feature/modbus/server/SelectTyped";
import { Device } from "@/platform/device";

/** Selects the Modbus server of a task form, or connects a new one. */
export const Select = () => {
  const openConnect = useConnectModal();
  return (
    <Device.Select
      source={TYPED_SOURCE}
      onConfigure={(deviceKey) => void openConnect({ deviceKey })}
      emptyContent="No Modbus servers connected"
      label="Modbus server"
      make={NETWORK.make}
      icon={NETWORK.icon}
      locationFormat={NETWORK.location}
      connect={{
        title: NETWORK.title,
        open: () => openConnect(),
        resource: modbus.server.TYPE_RESOURCE_ID,
      }}
    />
  );
};
