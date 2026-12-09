// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { getCurrent, onOpenUrl } from "@tauri-apps/plugin-deep-link";

import { Arc } from "@/feature/arc";
import { CAN } from "@/feature/can";
import { Channel } from "@/feature/channel";
import { Core } from "@/feature/core";
import { Device } from "@/feature/device";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { ICD } from "@/feature/icd";
import { LabJack } from "@/feature/labjack";
import { LinePlot } from "@/feature/lineplot";
import { Link } from "@/feature/link";
import { Log } from "@/feature/log";
import { Modbus } from "@/feature/modbus";
import { NI } from "@/feature/ni";
import { Project } from "@/feature/project";
import { Range } from "@/feature/range";
import { Schematic } from "@/feature/schematic";
import { Serial } from "@/feature/serial";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { FLAGS } from "@/flags";
import { Session } from "@/session";

const useNoLinks = () => ({});
const useTypedLabJackDeviceLinks = () => ({ labjack_device: LabJack.Device.useLink() });
const useLabJackDeviceLinks = FLAGS.typedLabJackDevices
  ? useTypedLabJackDeviceLinks
  : useNoLinks;
const useTypedHTTPLinks = () => ({ http_server: HTTP.Server.useLink() });
const useHTTPLinks = FLAGS.typedHTTPServers ? useTypedHTTPLinks : useNoLinks;
const useTypedSerialLinks = () => ({ serial_port: Serial.Port.useLink() });
const useSerialLinks = FLAGS.typedSerialPorts ? useTypedSerialLinks : useNoLinks;
const useTypedTCPLinks = () => ({ tcp_server: TCP.Server.useLink() });
const useTCPLinks = FLAGS.typedTCPServers ? useTypedTCPLinks : useNoLinks;
const useTypedUDPLinks = () => ({ udp_socket: UDP.Socket.useLink() });
const useUDPLinks = FLAGS.typedUDPSockets ? useTypedUDPLinks : useNoLinks;
const useTypedCANLinks = () => ({ can_bus: CAN.Bus.useLink() });
const useCANLinks = FLAGS.typedCANBuses ? useTypedCANLinks : useNoLinks;

const DEPS =
  Session.Runtime.ENGINE === "tauri"
    ? Link.createTauriDeps({ getCurrent, onOpenUrl })
    : Link.createWebDeps();

const useLinks = (): void => {
  Link.useDeep(
    Core.useLink(),
    {
      arc: Arc.useLink(),
      channel: Channel.useLink(),
      device: Device.useLink(),
      ethercat_slave: EtherCAT.Slave.useLink(),
      ...useHTTPLinks(),
      icd: ICD.useLink(),
      ...useLabJackDeviceLinks(),
      lineplot: LinePlot.useLink(),
      log: Log.useLink(),
      modbus_server: Modbus.Server.useLink(),
      ni_device: NI.Device.useLink(),
      project: Project.useLink(),
      range: Range.useLink(),
      schematic: Schematic.useLink(),
      ...useSerialLinks(),
      table: Table.useLink(),
      task: Task.useLink(),
      ...useTCPLinks(),
      ...useUDPLinks(),
      ...useCANLinks(),
    },
    DEPS,
  );
};

// Synnax Desktop takes one link, its login, and Account.Guard handles that one.
export const useDeep: () => void = Session.Runtime.LINKS_DISABLED ? () => {} : useLinks;
