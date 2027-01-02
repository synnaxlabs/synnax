// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource, Synnax, task } from "@synnaxlabs/client";
import type { ComponentType } from "react";

import type { SelectListProps } from "@/platform/device/Select";

/** A place on a device that a channel can go to, such as a port or an entry. */
export interface DeviceAddress {
  /** The place as a task names it, such as "DIO4". */
  address: string;
  /** The terminal, such as "FIO4". Only one of its addresses can be in use. */
  terminal: string;
  /** What a person calls the place. Defaults to the address. */
  label?: string;
  /** The accessory connector the place is on, such as "Mux80 X3". */
  connector?: string;
  /** What a channel loses at the place, such as "0 to 2.5 V" for a small range. */
  note?: string;
  /** Only places of one kind can take each other's channels, such as "AI". */
  kind: string;
  /** Whether no task uses the terminal. */
  free: boolean;
}

export interface AddressKindArgs {
  address: string;
  /** The type of the task that uses the address. */
  taskType: string;
}

/** What a change of source needs to know about the devices of one type. */
export interface SourceConfig {
  /** The select of a device. */
  List: ComponentType<SelectListProps>;
  /** What a task form calls a place on the device, such as "Port". */
  label: string;
  /** The places on a device. Absent when a person types the address, as for Modbus. */
  addresses?: {
    /**
     * Lists the places on a device, given the tasks that use it. Returns undefined when
     * no scan has found them, so a person types the address.
     */
    retrieve: (
      client: Synnax,
      device: string,
      tasks: task.Task[],
    ) => Promise<DeviceAddress[] | undefined>;
    /** Returns the kind of an address in use. */
    kindOf: (args: AddressKindArgs) => string;
  };
}

/** The configs by the resource type of their devices. */
export type SourceConfigs = Partial<Record<resource.Type, SourceConfig>>;
