// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { suggestIdentifiers } from "@/feature/ni/device/identifier";
import {
  use,
  useChangeIdentifier,
  useReplace,
  useRetrieveMultiple,
  useSave,
} from "@/feature/ni/device/queries";
import { INTEGRATION_KEY, MAKE } from "@/feature/ni/device/types";
import { SCAN_TYPE } from "@/feature/ni/task/types";
import { Device } from "@/platform/device";

const ICON = <Icon.Logo.NI />;

const useConfigurable = (key: ni.device.Key): Device.Configurable => {
  const { name, identifier, alias } = use({ key });
  return {
    key,
    name,
    identifier: identifier ?? "",
    location: alias,
    configured: identifier != null,
    suggestIdentifiers: (name) => suggestIdentifiers({ location: alias, name }),
  };
};

const ALL = {};

const useFound = (): Device.Found[] | undefined =>
  useRetrieveMultiple(ALL).data?.map((d) => ({
    key: d.key,
    name: d.name,
    model: d.model,
    rack: d.rack,
    location: d.alias,
    configured: d.identifier != null,
    connected: d.status?.details.connected === true,
    fit: `${d.rack}/${d.model}`,
    status: d.status,
  }));

/** Binds the configure form and menu items to the NI device table. */
export const ADAPTER: Device.Adapter = {
  make: MAKE,
  resourceID: ni.device.resourceID,
  use: useConfigurable,
  useSave,
  useChangeIdentifier,
  useFound,
  useReplace,
};

const ListFound = ({ children }: Device.ListFoundProps) => children(useFound());

/** The hardware integration that lists and configures NI devices. */
export const HARDWARE: Device.Hardware = {
  key: INTEGRATION_KEY,
  name: "NI",
  title: "NI hardware",
  description: "DAQ cards, cDAQ chassis, and other NI-DAQmx devices.",
  icon: ICON,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "plain" },
  Configure: Device.createConfigure({ icon: ICON, adapter: ADAPTER }),
  ListFound,
  checks: [
    "NI-DAQmx is installed on that computer. NI hardware needs Windows or Linux.",
    "The device shows in NI MAX, and no other program reserves it.",
  ],
};
