// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, ethercat } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { useCommonNetwork } from "@/feature/ethercat/device/queries";
import {
  MAKE,
  SLAVE_MODEL,
  type SlaveProperties,
} from "@/feature/ethercat/device/types";
import { Slave } from "@/feature/ethercat/slave";
import { FLAGS } from "@/flags";
import { Device } from "@/platform/device";

const root = deep.path<{
  config: { channels: (ethercat.ReadChannel | ethercat.WriteChannel)[] };
}>();

export interface SelectSlaveProps extends Pick<Device.SelectProps, "onChange"> {
  /** Path to the slave device field in the form. */
  path: deep.Target<device.Key | undefined>;
}

const filterByNetwork = (d: device.Device, network: string) =>
  network === "" || (d.properties as SlaveProperties | undefined)?.network === network;

const SOURCE = FLAGS.typedEtherCATDevices ? Slave.SELECT_SOURCE : undefined;
const CONFIGURE_HARDWARE = FLAGS.typedEtherCATDevices ? Slave.HARDWARE : HARDWARE;

export const SelectSlave = ({ path, onChange }: SelectSlaveProps): ReactElement => {
  const channels = Form.useFieldValue(root.config.channels) ?? [];
  const network = useCommonNetwork(channels);
  const configure = Device.useConfigureModal();
  const find = Device.useFindModal();
  const filter = (d: device.Device) => filterByNetwork(d, network);
  // The generic find view returns generic keys, which the typed source cannot read.
  const connect = FLAGS.typedEtherCATDevices
    ? undefined
    : { title: HARDWARE.title, open: () => find({ hardware: HARDWARE, filter }) };
  return (
    <Device.Select
      path={path}
      label="Device"
      source={SOURCE}
      onConfigure={(deviceKey) =>
        configure({ deviceKey, hardware: CONFIGURE_HARDWARE })
      }
      emptyContent="No EtherCAT devices discovered"
      make={MAKE}
      model={SLAVE_MODEL}
      icon={HARDWARE.icon}
      locationFormat={HARDWARE.location}
      filter={filter}
      onChange={onChange}
      connect={connect}
    />
  );
};
