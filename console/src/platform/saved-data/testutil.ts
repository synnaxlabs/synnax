// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type Synnax } from "@synnaxlabs/client";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";

/**
 * Creates the second of the minute, in a minute that no other spec uses. A dialog
 * reads the ranges of every spec on the Core, so each spec needs its own time.
 */
const createClock = (): ((second: number) => TimeStamp) => {
  const start = TimeStamp.seconds(Math.floor(Math.random() * 1e7) * 60);
  return (second) => start.add(TimeSpan.seconds(second));
};

/** A channel with 160 B of saved data, its clock included. */
export interface TestSavedData {
  ch: channel.Channel;
  at: (second: number) => TimeStamp;
  /** @returns the time from one second to another. */
  between: (start: number, end: number) => TimeRange;
}

/** Creates a channel that holds 1 to 10, one sample each second, from before 1990. */
export const createTestSavedData = async (
  client: Synnax,
  init: Partial<channel.New> = {},
): Promise<TestSavedData> => {
  const ch = await client.channels.create({
    name: uniqueName("data"),
    dataType: DataType.FLOAT64,
    ...init,
  });
  const at = createClock();
  const seconds = Array.from({ length: 10 }, (_, i) => i + 1);
  await client.write(at(1), { time: seconds.map(at), [ch.key]: seconds });
  return { ch, at, between: (start, end) => new TimeRange(at(start), at(end)) };
};
