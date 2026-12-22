// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer } from "@synnaxlabs/client";

interface Text {
  message: string;
  /** What happened, before the names of the channels. */
  what: string;
  /** Why, and what to do. */
  why: string;
}

const LEFT_OUT: Text = {
  message: "Core left out samples",
  what: "The Core left out samples of these channels",
  why: "A sample must have a later time than the one stored before it.",
};

const NOT_STORED: Omit<Text, "why"> = {
  message: "Samples not in the history",
  what: "The Core sent these samples live, but they are not in the history",
};

const TEXTS: Record<number, Text> = {
  [framer.LateOutcome.Old]: {
    message: "Old commands stored, not sent on",
    what: "The Core stored old commands to these channels, but did not send them on",
    why:
      "Each one was more than 1 s older than a command from another source. Check the " +
      "clocks of the Core, the Driver and its devices.",
  },
  [framer.LateOutcome.DataOnClock]: {
    ...NOT_STORED,
    why:
      "Their index also times data, and Synnax never changes the time of data. Give " +
      "each command channel an index of its own.",
  },
  [framer.LateOutcome.FutureStored]: {
    ...NOT_STORED,
    why:
      "A sample from the future is stored on the channel already. Check the clocks of " +
      "the Driver and its devices.",
  },
  [framer.LateOutcome.NotCommand]: {
    ...NOT_STORED,
    why:
      "The Core does not know this channel as a command, so it did not change the " +
      "time. To store late samples, command it from a schematic or a hardware write " +
      "task, then take control again.",
  },
};

/**
 * Describes samples that the Core did not both store and stream for their time. The
 * text holds no count and no time, so that repeats show as one status.
 * @param outcome - What the Core did with the samples. A value that this client does
 * not know reads as samples left out.
 * @param names - The names of their channels.
 */
export const describeLate = (
  outcome: number,
  names: string[],
): { message: string; description: string } => {
  const { message, what, why } = TEXTS[outcome] ?? LEFT_OUT;
  return { message, description: `${what}: ${names.join(", ")}. ${why}` };
};
