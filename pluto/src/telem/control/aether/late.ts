// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { framer } from "@synnaxlabs/client";

// Why the Core streamed late samples but did not store them, and what to do.
const CAUSES: Record<number, string> = {
  [framer.LateOutcome.IndexTimesData]:
    "Their index also times data, and Synnax never changes the time of data. Give " +
    "each command channel an index of its own.",
  [framer.LateOutcome.Future]:
    "A sample from the future is stored on the channel already. Check the clocks of " +
    "the Driver and its devices.",
  [framer.LateOutcome.NotCommand]:
    "The Core does not know this channel as a command, so it did not change the " +
    "time. To store late samples, command it from a schematic or a hardware write " +
    "task, then take control again.",
};

/**
 * Describes samples that the Core did not both store and stream for their time. The
 * text holds no count and no time, so that repeats show as one status.
 * @param outcome - What the Core did with the samples.
 * @param names - The names of their channels.
 */
export const describeLate = (
  outcome: number,
  names: string[],
): { message: string; description: string } => {
  const channels = names.join(", ");
  const cause = CAUSES[outcome];
  if (cause == null)
    return {
      message: "Core left out samples",
      description:
        `The Core left out samples of these channels: ${channels}. A sample must ` +
        "have a later time than the one stored before it.",
    };
  return {
    message: "Samples not in the history",
    description:
      "The Core sent these samples live, but they are not in the history: " +
      `${channels}. ${cause}`,
  };
};
