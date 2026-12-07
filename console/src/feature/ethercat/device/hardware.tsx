// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Configure } from "@/feature/ethercat/device/Configure";
import { formatLocation } from "@/feature/ethercat/device/location";
import { ScanAction } from "@/feature/ethercat/device/ScanAction";
import {
  INTEGRATION_KEY,
  isConfigured,
  isConnected,
  MAKE,
  SLAVE_MODEL,
} from "@/feature/ethercat/device/types";
import { useRetrieveMultiple as useMasters } from "@/feature/ethercat/master/queries";
import { slotOf } from "@/feature/ethercat/slave/hardware";
import { useRetrieveMultiple } from "@/feature/ethercat/slave/queries";
import { SCAN_TYPE } from "@/feature/ethercat/types";
import type { Device } from "@/platform/device";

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
      status: s.status,
    };
  });
};

const ListFound = ({ children }: Device.ListFoundProps) => children(useFound());

export const HARDWARE: Device.Hardware = {
  key: INTEGRATION_KEY,
  name: "EtherCAT",
  title: "EtherCAT network",
  description: "Modules on an EtherCAT network adapter.",
  icon: <Icon.Logo.EtherCAT />,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "slot" },
  Configure,
  ScanAction,
  ListFound,
  modelNames: { [SLAVE_MODEL]: "Module" },
  checks: [
    "The Driver can open the adapter. On Windows, this needs Npcap, installed with " +
      "the default options. On Linux, it needs root or CAP_NET_RAW.",
    "The modules have power and a cable to that adapter.",
  ],
};
