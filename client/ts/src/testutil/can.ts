// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, TimeStamp } from "@synnaxlabs/x";

import type { can } from "@/can";
import type Synnax from "@/client";
import type { rack } from "@/rack";
import type { status } from "@/status";
import { task } from "@/task";

/** The status that a stand-in Driver answers a command with. */
export interface DriverReply {
  variant: status.Variant;
  message: string;
  description?: string;
  data?: unknown;
}

/** A stand-in Driver that answers one command. */
export interface StandInDriver {
  /** Resolves once the Driver answers. */
  answered: Promise<void>;
}

/**
 * Stands in for the Driver of the rack. It creates the CAN scan task of the rack, then
 * answers the next list interfaces command of that task with the reply. A command of
 * another type gets no answer.
 */
export const createCANScanDriver = async (
  client: Synnax,
  r: rack.Rack,
  reply: DriverReply,
): Promise<StandInDriver> => {
  const scanner = await r.createTask({
    name: "CAN Scanner",
    type: "can_scan",
    config: {},
    internal: true,
  });
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const answer = async (): Promise<void> => {
    while (true) {
      const fr = await streamer.read();
      const cmd = fr
        .get(task.COMMAND_CHANNEL_NAME)
        .toStrings()
        .map((s) => binary.JSON_CODEC.decodeString(s, task.commandZ))
        .find((c) => c.task === scanner.key && c.type === "list_interfaces");
      if (cmd == null) continue;
      await client.statuses.set({
        owner: task.resourceID(scanner.key),
        name: scanner.name,
        variant: reply.variant,
        message: reply.message,
        description: reply.description ?? "",
        time: TimeStamp.now(),
        details: {
          running: true,
          cmd: cmd.key,
          configHash: "",
          rack: r.key,
          data: reply.data,
        },
      });
      return;
    }
  };
  const answered = answer().finally(() => streamer.close());
  return { answered };
};

/**
 * Creates the reply of a Driver that lists the interfaces.
 * @param interfaces - The interfaces that the Driver finds.
 * @param failures - Why its backends could not list others.
 */
export const createListInterfacesReply = (
  interfaces: can.Interface[],
  failures: can.ListFailure[] = [],
): DriverReply => ({
  variant: failures.length > 0 ? "warning" : "success",
  message:
    failures.length > 0 ? "Failed to list all CAN interfaces" : "Listed CAN interfaces",
  description: failures.map((f) => f.message).join("\n"),
  data: { interfaces, failures },
});
