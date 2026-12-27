// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, TimeStamp } from "@synnaxlabs/x";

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

export interface ScanDriverParams {
  /** The rack of the Driver. */
  rack: rack.Rack;
  /** The name of the scan task. */
  name: string;
  /** The type of the scan task. */
  type: string;
  /** The type of the command that the Driver answers. */
  command: string;
  reply: DriverReply;
}

/**
 * Stands in for the Driver of the rack. It creates a scan task on the rack, then
 * answers the next command of that task with the reply. A command of another type gets
 * no answer.
 */
export const createScanDriver = async (
  client: Synnax,
  { rack, name, type, command, reply }: ScanDriverParams,
): Promise<StandInDriver> => {
  const scanner = await rack.createTask({ name, type, config: {}, internal: true });
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  const answer = async (): Promise<void> => {
    while (true) {
      const fr = await streamer.read();
      const cmd = fr
        .get(task.COMMAND_CHANNEL_NAME)
        .toStrings()
        .map((s) => binary.JSON_CODEC.decodeString(s, task.commandZ))
        .find((c) => c.task === scanner.key && c.type === command);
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
          rack: rack.key,
          data: reply.data,
        },
      });
      return;
    }
  };
  const answered = answer().finally(() => streamer.close());
  return { answered };
};
