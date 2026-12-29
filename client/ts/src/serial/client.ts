// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import type { rack } from "@/rack";
import { serialPort } from "@/serial/port";
import {
  LIST_PORTS_COMMAND_TYPE,
  type ListedPort,
  listPortsReplyZ,
  SCAN_TYPE,
} from "@/serial/scan";
import { status } from "@/status";
import type { task } from "@/task";

const scanSchemas = {
  type: z.literal(SCAN_TYPE),
  config: z.record(z.string(), z.unknown()),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export interface ClientConfig extends serialPort.ClientConfig {
  tasks: task.Client;
}

export interface ListPortsParams {
  /** How long to wait for the Driver to answer. Defaults to 10 seconds. */
  timeout?: CrudeTimeSpan;
}

/** Client groups the clients of the serial resources. */
export class Client {
  readonly ports: serialPort.Client;
  private readonly tasks: task.Client;

  constructor(cfg: ClientConfig) {
    this.ports = new serialPort.Client(cfg);
    this.tasks = cfg.tasks;
  }

  /**
   * Lists the serial ports that the Driver of a rack finds on its host. It opens no
   * port, so it does not disturb a task that uses one.
   * @param rack - The key of the rack.
   * @returns the ports, sorted by path.
   * @throws {NotFoundError} if the rack has no serial scan task, as on a Driver that
   * never had the serial integration on.
   * @throws the message and description of the reply when the Driver cannot list its
   * ports.
   * @throws once the timeout passes, or when the Driver of the rack stops.
   */
  async listPorts(
    rack: rack.Key,
    { timeout = TimeSpan.seconds(10) }: ListPortsParams = {},
  ): Promise<ListedPort[]> {
    const scan = await this.tasks.retrieve({
      type: SCAN_TYPE,
      rack,
      one: true,
      schemas: scanSchemas,
    });
    const reply = await scan.executeCommandSync({
      type: LIST_PORTS_COMMAND_TYPE,
      timeout,
    });
    if (reply.variant === "error") throw status.toError(reply);
    return listPortsReplyZ.parse(reply.details.data).ports;
  }
}
