// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * This example shows how to create a named range in Synnax, which can be used to identify
 * and lookup specific periods of time in your data.
 *
 * We'll write data to a channel, and then create a range that spans the entire time range
 * of the data. Then, we'll show how to read the data back using the range.
 */

import { DataType, Synnax, TimeSpan, TimeStamp } from "@synnaxlabs/client";

// Connect to a locally running, insecure Synnax cluster. If your connection parameters
// are different, enter them here. See
// https://docs.synnaxlabs.com/reference/client/quick-start.
const client = new Synnax({
  host: "localhost",
  port: 9090,
  username: "synnax",
  password: "synnax-test-password",
  insecure: true,
});

// Create a data channel that will be used to store our fake sensor data.
const dataChannel = await client.channels.create(
  {
    name: "create_range_data",
    dataType: DataType.FLOAT64,
  },
  { retrieveIfNameExists: true },
);

// We'll start our write at the current time. A second run reuses the same channel, so if
// an earlier run wrote data that ends after now, start one period after that data
// instead. Writing over stored data fails.
const PERIOD = TimeSpan.milliseconds(10);
let start = TimeStamp.now();
const stored = await client.readLatest([dataChannel.name], 1);
const lastTime = stored.time(dataChannel.name).as("bigint").at(-1);
if (lastTime != null) start = TimeStamp.max(start, new TimeStamp(lastTime).add(PERIOD));

// Define the data. The end of the range is one period after the last sample.
const SAMPLE_COUNT = 1000;
const end = start.add(PERIOD.mult(SAMPLE_COUNT));
const timeData = BigInt64Array.from({ length: SAMPLE_COUNT }, (_, i) =>
  start.add(PERIOD.mult(i)).valueOf(),
);
const data = Float64Array.from({ length: SAMPLE_COUNT }, (_, i) => Math.sin(i * 0.01));

// Write the data to the Synnax cluster, with the time of each sample.
await client.write(start, { time: timeData, [dataChannel.name]: data });

// Create a range that spans the start and end of the data.
const exampleRange = await client.ranges.create({
  name: "create_range_range",
  timeRange: { start, end },
});

// We can pull the data and its times from the range by the name of the channel.
const frame = await exampleRange.read(["create_range_data"]);
const rangeTimeData = frame.time("create_range_data");
const rangeData = frame.get("create_range_data");

console.log("Time:", rangeTimeData.at(0), "to", rangeTimeData.at(-1));
console.log("Data:", rangeData.at(0), "to", rangeData.at(-1));

client.close();
