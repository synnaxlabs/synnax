// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ethercat } from "@synnaxlabs/client";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { MAKE, SLAVE_MODEL } from "@/feature/ethercat/device/types";
import { SELECT_SOURCE } from "@/feature/ethercat/slave/Select";
import { Device } from "@/platform/device";

export interface SelectSlaveProps extends Pick<Device.SelectProps, "onChange"> {
  /** Path to the slave field in the form. */
  path: deep.Target<ethercat.slave.Key | undefined>;
}

export const SelectSlave = ({ path, onChange }: SelectSlaveProps): ReactElement => {
  const configure = Device.useConfigureModal();
  return (
    <Device.Select
      path={path}
      label="Device"
      source={SELECT_SOURCE}
      onConfigure={(deviceKey) => configure({ deviceKey, hardware: HARDWARE })}
      emptyContent="No EtherCAT devices discovered"
      make={MAKE}
      model={SLAVE_MODEL}
      icon={HARDWARE.icon}
      locationFormat={HARDWARE.location}
      onChange={onChange}
    />
  );
};
