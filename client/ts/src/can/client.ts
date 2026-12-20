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

import { canBus } from "@/can/bus";
import {
  type Interface,
  interfaceZ,
  LIST_INTERFACES_COMMAND_TYPE,
  SCAN_TYPE,
} from "@/can/scan";
import type { rack } from "@/rack";
import { status } from "@/status";
import type { task } from "@/task";

const scanSchemas = {
  type: z.literal(SCAN_TYPE),
  config: z.record(z.string(), z.unknown()),
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

const listInterfacesResultZ = z.object({ interfaces: z.array(interfaceZ) });

export interface ClientConfig extends canBus.ClientConfig {
  tasks: task.Client;
}

export interface ListInterfacesParams {
  /** How long to wait for the Driver to answer. Defaults to 10 seconds. */
  timeout?: CrudeTimeSpan;
}

/** Client groups the clients of the CAN resources. */
export class Client {
  readonly buses: canBus.Client;
  private readonly tasks: task.Client;

  constructor(cfg: ClientConfig) {
    this.buses = new canBus.Client(cfg);
    this.tasks = cfg.tasks;
  }

  /**
   * Lists the CAN interfaces that the Driver of a rack finds on its host. It opens and
   * changes no interface.
   * @param rack - The key of the rack.
   * @returns the interfaces in the order that the host gives them.
   * @throws {NotFoundError} if the rack has no CAN scan task, as on a Driver whose
   * platform has no CAN backend.
   * @throws the message and description of the reply when the Driver fails to list
   * the interfaces.
   * @throws once the timeout passes, or when the Driver of the rack stops.
   */
  async listInterfaces(
    rack: rack.Key,
    { timeout = TimeSpan.seconds(10) }: ListInterfacesParams = {},
  ): Promise<Interface[]> {
    const scan = await this.tasks.retrieve({
      type: SCAN_TYPE,
      rack,
      one: true,
      schemas: scanSchemas,
    });
    const reply = await scan.executeCommandSync({
      type: LIST_INTERFACES_COMMAND_TYPE,
      timeout,
    });
    if (reply.variant === "error") throw status.toError(reply);
    return listInterfacesResultZ.parse(reply.details.data).interfaces;
  }
}
