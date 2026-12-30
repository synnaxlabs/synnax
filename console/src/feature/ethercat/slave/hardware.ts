// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";

import {
  formatLocation,
  type Slot,
  suggestIdentifiers,
} from "@/feature/ethercat/device/location";
import {
  isConfigured,
  isConnected,
  MAKE,
  SLAVE_MODEL,
} from "@/feature/ethercat/device/types";
import {
  useRetrieveMultiple as useMasters,
  useSuspended as useMaster,
} from "@/feature/ethercat/master/queries";
import {
  useChangeIdentifier,
  useReplace,
  useRetrieveMultiple,
  useSave,
  useSuspended,
} from "@/feature/ethercat/slave/queries";
import type { Device } from "@/platform/device";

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

const ALL = {};

const useFound = (): Device.Found[] | undefined => {
  const slaves = useRetrieveMultiple(ALL).data;
  const masters = useMasters(ALL).data;
  if (slaves == null || masters == null) return undefined;
  return slaves.map((s) => {
    const master = masters.find(({ key }) => key === s.master);
    const slot = master == null ? null : slotOf(master, s.key);
    return {
      key: s.key,
      name: s.name,
      model: SLAVE_MODEL,
      rack: s.rack,
      location: slot == null ? "" : formatLocation("", slot),
      configured: isConfigured(s),
      connected: isConnected(s),
      disabled: s.disabled,
      // The revision can differ, since a slave on its other bus port gives another one.
      fit: `${s.master}/${s.vendorId}/${s.productCode}`,
      status: s.status,
    };
  });
};

/** Binds the configure form and menu items to the typed EtherCAT slave table. */
export const ADAPTER: Device.Adapter = {
  make: MAKE,
  resourceID: ethercat.slave.resourceID,
  use: useConfigurable,
  useSave,
  useChangeIdentifier,
  useFound,
  useReplace,
  replaceNote: "Synnax first stops the EtherCAT tasks on the bus.",
};
