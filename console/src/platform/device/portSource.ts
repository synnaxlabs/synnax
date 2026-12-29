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

/** A port of a device that a channel can go to. */
export interface DevicePort {
  /** The port as a task names it, such as "DIO4". */
  address: string;
  /** The place on the device, such as "FIO4". Only one of its ports can be in use. */
  terminal: string;
  /** What a person calls the port. Defaults to the address. */
  label?: string;
  /** The accessory connector the port is on, such as "Mux80 X3". */
  connector?: string;
  /** Only ports of one kind can take each other's channels, such as "AI". */
  kind: string;
  /** Whether no task uses the terminal. */
  free: boolean;
}

export interface PortKindArgs {
  address: string;
  /** The type of the task that uses the port. */
  taskType: string;
}

/** What the change of ports needs to know about the devices of one type. */
export interface PortSource {
  /** The select of a device. */
  List: ComponentType<SelectListProps>;
  /** The ports of a device. Absent when a person types the address, as for Modbus. */
  ports?: {
    /**
     * Lists the ports of a device, given the tasks that use it. Returns undefined when
     * no scan has found them, so a person types the address.
     */
    retrieve: (
      client: Synnax,
      device: string,
      tasks: task.Task[],
    ) => Promise<DevicePort[] | undefined>;
    /** Returns the kind of a port in use. */
    kindOf: (args: PortKindArgs) => string;
  };
}

/** The sources by the resource type of their devices. */
export type PortSources = Partial<Record<resource.Type, PortSource>>;
