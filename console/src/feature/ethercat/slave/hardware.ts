// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";

import { HARDWARE as LEGACY_HARDWARE } from "@/feature/ethercat/device/hardware";
import {
  formatLocation,
  type Slot,
  suggestIdentifiers,
} from "@/feature/ethercat/device/location";
import { MAKE } from "@/feature/ethercat/device/types";
import { useSuspended as useMaster } from "@/feature/ethercat/master/queries";
import {
  useChangeIdentifier,
  useSave,
  useSuspended,
} from "@/feature/ethercat/slave/queries";
import { Device } from "@/platform/device";

/** @returns the bus slot of the slave on the master, or null if the bus lacks it. */
export const slotOf = (
  { networkName, interface: iface, slaves }: ethercat.master.Master,
  key: ethercat.slave.Key,
): Slot | null => {
  const index = slaves.indexOf(key);
  // The Driver lists the slaves in bus order and numbers their slots from 1.
  return index === -1
    ? null
    : { networkName: networkName || iface, position: index + 1 };
};

const useConfigurable = (key: ethercat.slave.Key): Device.Configurable => {
  const { name, identifier, master } = useSuspended({ key });
  const slot = slotOf(useMaster({ key: master }), key);
  return {
    key,
    name,
    identifier,
    location: slot == null ? "" : formatLocation("", slot),
    configured: identifier !== "",
    suggestIdentifiers: () => (slot == null ? [] : suggestIdentifiers(slot)),
  };
};

/** Binds the configure form and menu items to the typed EtherCAT slave table. */
export const ADAPTER: Device.Adapter = {
  make: MAKE,
  resourceID: ethercat.slave.resourceID,
  use: useConfigurable,
  useSave,
  useChangeIdentifier,
};

/** The hardware integration whose configure form writes the typed slave table. */
export const HARDWARE: Device.Hardware = {
  ...LEGACY_HARDWARE,
  Configure: Device.createConfigure({ icon: LEGACY_HARDWARE.icon, adapter: ADAPTER }),
};
