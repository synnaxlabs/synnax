// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EtherCAT } from "@/feature/ethercat";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { Device } from "@/platform/device";

/** Provides the dialog that changes the source of channels on every kind of device. */
export const ChangeSourceProvider = Device.createChangeSourceProvider({
  labjack_device: LabJack.Task.SOURCE_CONFIG,
  ni_device: NI.Task.SOURCE_CONFIG,
  ethercat_slave: EtherCAT.Task.SOURCE_CONFIG,
  modbus_server: { List: Modbus.Server.TYPED_SOURCE.List, label: "Address" },
  opcua_server: { List: OPCUA.Server.TYPED_SOURCE.List, label: "Node ID" },
  logix_controller: { List: Logix.Controller.SelectList, label: "Tag" },
});
