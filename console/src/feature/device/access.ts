// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  can,
  ethercat,
  http,
  kafka,
  labjack,
  modbus,
  mqtt,
  ni,
  opcua,
  type resource,
  serial,
  sift,
  tcp,
  udp,
} from "@synnaxlabs/client";
import { Access } from "@synnaxlabs/pluto";

const TYPE_RESOURCE_IDS: resource.ID[] = [
  can.bus.TYPE_RESOURCE_ID,
  ethercat.master.TYPE_RESOURCE_ID,
  ethercat.slave.TYPE_RESOURCE_ID,
  http.server.TYPE_RESOURCE_ID,
  kafka.cluster.TYPE_RESOURCE_ID,
  labjack.device.TYPE_RESOURCE_ID,
  modbus.server.TYPE_RESOURCE_ID,
  mqtt.broker.TYPE_RESOURCE_ID,
  ni.chassis.TYPE_RESOURCE_ID,
  ni.device.TYPE_RESOURCE_ID,
  opcua.server.TYPE_RESOURCE_ID,
  serial.port.TYPE_RESOURCE_ID,
  sift.environment.TYPE_RESOURCE_ID,
  tcp.server.TYPE_RESOURCE_ID,
  udp.socket.TYPE_RESOURCE_ID,
];

/** @returns whether the user can read the devices of at least one integration. */
export const useRetrieveGranted = (): boolean =>
  Access.useAnyGranted({ objects: TYPE_RESOURCE_IDS, action: "retrieve" });

/** @returns whether the user can connect a device of at least one integration. */
export const useCreateGranted = (): boolean =>
  Access.useAnyGranted({ objects: TYPE_RESOURCE_IDS, action: "create" });
