// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, rack, status } from "@synnaxlabs/client";
import type { Icon } from "@synnaxlabs/lyra/icon";
import type { Location } from "@synnaxlabs/pluto";
import type { ComponentType, ReactElement } from "react";

import type {
  ConfigureProps,
  ConnectProps,
  ScanActionProps,
} from "@/platform/device/types";

export interface Integration {
  /** The name a rack lists in its integrations when its Driver runs this one. */
  key: string;
  /** The display name, such as "OPC UA". */
  name: string;
  /** What the user connects, such as "OPC UA server". */
  title: string;
  description: string;
  icon: Icon.ReactElement;
  /** The make of the devices this integration connects. */
  make: string;
  /** The type of the scan task each Driver runs for this integration, if it has one. */
  scanType?: string;
  /** How the locations of its devices read. */
  location: Location.Format;
}

/** An integration the user connects to by address. */
export interface Network extends Integration {
  Connect: ComponentType<ConnectProps>;
  /**
   * True when the Driver cannot tell whether it reaches a device, as for UDP. Its
   * selects show no connection state.
   */
  connectionless?: boolean;
}

/** A device that the find view lists. */
export interface Found {
  key: string;
  name: string;
  model: string;
  rack: rack.Key;
  /** Where the device is in the words of the user. Empty when it has no location. */
  location: string;
  configured: boolean;
  /** Whether the last scan found the device. */
  connected: boolean;
  status?: status.Status;
}

export interface ListFoundProps {
  /** Renders the devices of the integration, or undefined until they load. */
  children: (devices: Found[] | undefined) => ReactElement;
}

/** An integration whose hardware the Driver finds by scanning. */
export interface Hardware extends Integration {
  scanType: string;
  /**
   * What to check when the Driver does not find the hardware. The find view lists these
   * after a check that the Driver runs on the computer the hardware connects to.
   */
  checks: string[];
  /** The form that names a found device and sets it up. */
  Configure: ComponentType<ConfigureProps>;
  /**
   * Returns where a found device is in the words of the user, such as "Ethernet 2, slot
   * 3". The device holds its properties in the form that the Core stores them in.
   * Without it, the find view shows the location of the device.
   */
  formatLocation?: (device: device.Device) => string;
  /**
   * The names that the find view and the new device pop-up show in place of the models
   * of found devices.
   */
  modelNames?: Record<string, string>;
  /**
   * An action beside the status of a scan task that warns or fails, such as one that
   * fixes the problem. It renders nothing when it does not apply.
   */
  ScanAction?: ComponentType<ScanActionProps>;
  /**
   * Lists the devices of the integration for the find view. Without it, the find view
   * lists the generic devices of the make.
   */
  ListFound?: ComponentType<ListFoundProps>;
}
