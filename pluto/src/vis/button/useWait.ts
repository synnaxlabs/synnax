// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import type { Mode } from "@/vis/button/use";
import type { UseReportedProps, UseReportedReturn } from "@/vis/button/useReported";
import { Command } from "@/vis/command";
import type { command } from "@/vis/command/aether";
import type { Options } from "@/vis/options";
import { StateIndicator } from "@/vis/stateIndicator";

// The value that a button sends, and the value that a momentary button takes it back
// with.
const PRESSED = { key: "pressed", name: "Pressed", value: 1 };
const RELEASED = { key: "released", name: "Released", value: 0 };
const COMMANDS: Options.State[] = [PRESSED, RELEASED];

const CHANNEL = "command";

export interface UseWaitProps
  extends
    Pick<UseReportedProps, "aetherKey" | "stateChannel">,
    Pick<UseReportedReturn, "on" | "received"> {
  commandChannel: channel.Key;
  /** deleted is true when the Core deleted the state channel. */
  deleted: boolean;
  mode: Mode;
  /** lost is true when another took control of the button. */
  lost: boolean;
}

export interface UseWaitReturn {
  /** What the button shows of its last press. */
  wait: command.WaitPhase;
  /** onPress marks a press that went out. */
  onPress: () => void;
  /** onRelease marks a momentary press that ended. */
  onRelease: () => void;
}

/**
 * useWait follows a press of a button until its device reports a state that is on. A
 * button with no state channel, or a deleted one, waits for nothing.
 */
export const useWait = ({
  aetherKey,
  commandChannel,
  stateChannel,
  deleted,
  mode,
  lost,
  on,
  received,
}: UseWaitProps): UseWaitReturn => {
  const reports = primitive.isNonZero(stateChannel) && !deleted;
  // A pulse takes its own value back, so its channel cannot tell who did.
  const follows = reports && mode !== "pulse";
  const { key } = StateIndicator.use({
    aetherKey,
    source: telem.streamChannelValue({ channel: follows ? commandChannel : 0 }),
    options: COMMANDS,
  });
  const { sent, record, release } = Command.useSent<string>({
    reported: { [CHANNEL]: key ?? null },
    lost,
    channels: [commandChannel, stateChannel],
  });
  const reported = on ? PRESSED.key : RELEASED.key;
  return {
    wait: Command.useWait({ sent, reports, reported: received ? reported : null }),
    onPress: () => record(CHANNEL, PRESSED.key),
    onRelease: release,
  };
};
