// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

import { suggestIdentifiers } from "@/feature/labjack/device/identifier";
import {
  useChangeIdentifier,
  useSave,
  useSuspended,
} from "@/feature/labjack/device/queries";
import {
  INTEGRATION_KEY,
  MAKE,
  SCAN_TYPE,
  SCHEMAS,
  ZERO_PROPERTIES,
} from "@/feature/labjack/device/types";
import { Device } from "@/platform/device";

const ICON = <Icon.Logo.LabJack />;

/** Binds the configure form and menu items to the generic device table. */
export const ADAPTER = Device.createLegacyAdapter({
  make: MAKE,
  zeroProperties: ZERO_PROPERTIES,
  schemas: SCHEMAS,
  suggestIdentifiers,
});

const useConfigurable = (key: labjack.device.Key): Device.Configurable => {
  const { name, identifier, serial, model, connection } = useSuspended({ key });
  return {
    key,
    name,
    identifier,
    location: connection,
    configured: identifier !== "",
    suggestIdentifiers: () => suggestIdentifiers({ key: String(serial), model }),
  };
};

/** Binds the configure form and menu items to the typed LabJack device table. */
export const TYPED_ADAPTER: Device.Adapter = {
  make: MAKE,
  resourceID: labjack.device.resourceID,
  use: useConfigurable,
  useSave,
  useChangeIdentifier,
};

export const HARDWARE: Device.Hardware = {
  key: INTEGRATION_KEY,
  name: "LabJack",
  title: "LabJack hardware",
  description: "T4, T7, and T8 devices over USB or Ethernet.",
  icon: ICON,
  make: MAKE,
  scanType: SCAN_TYPE,
  location: { shape: "plain" },
  Configure: Device.createConfigure({ icon: ICON, adapter: ADAPTER }),
  checks: [
    "LJM is installed on that computer. LabJack hardware needs Windows or macOS.",
    "Kipling and other LabJack programs are closed, because they hold the device.",
  ],
};

/** The hardware integration whose configure form writes the typed LabJack device
 * table. */
export const TYPED_HARDWARE: Device.Hardware = {
  ...HARDWARE,
  Configure: Device.createConfigure({ icon: ICON, adapter: TYPED_ADAPTER }),
};
