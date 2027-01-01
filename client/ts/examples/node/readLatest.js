// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * This example demonstrates how to read the latest N samples from a Synnax channel. We'll:
 * 1. Create a channel for values
 * 2. Write some sample data to this channel
 * 3. Read the latest N samples and their times
 * 4. Print the results
 *
 * This pattern is useful for real-time monitoring applications where you need to access
 * the most recent data points.
 */

import { DataType, Synnax, TimeSpan, TimeStamp } from "@synnaxlabs/client";

// Connect to a locally running, insecure Synnax cluster. If your connection parameters
// are different, enter them here. See https://docs.synnaxlabs.com/reference/client/quick-start.
const client = new Synnax({
  host: "localhost",
  port: 9090,
  username: "synnax",
  password: "synnax-test-password",
  insecure: true,
});

// Create a data channel that will be used to store our data.
const dataChannel = await client.channels.create(
  {
    name: "read_latest_data",
    dataType: DataType.FLOAT32,
  },
  { retrieveIfNameExists: true },
);

const SAMPLE_COUNT = 100;

// We'll start our write at the current time. A second run reuses the same channel, so if
// an earlier run wrote data that ends after now, start one period after that data
// instead. Writing over stored data fails.
const PERIOD = TimeSpan.milliseconds(20);
let start = TimeStamp.now();
const stored = await client.readLatest([dataChannel.name], 1);
const lastTime = stored.time(dataChannel.name).as("bigint").at(-1);
if (lastTime != null) start = TimeStamp.max(start, new TimeStamp(lastTime).add(PERIOD));

// Space the int64 timestamps one period apart.
const stamps = BigInt64Array.from({ length: SAMPLE_COUNT }, (_, i) =>
  start.add(PERIOD.mult(i)).valueOf(),
);

// Generate a sine wave with some noise as our data
const data = Float32Array.from(
  { length: SAMPLE_COUNT },
  (_, i) => Math.sin(1 + (i * 9) / SAMPLE_COUNT) * 20 + (Math.random() - 0.5),
);

// Write the data to the Synnax cluster, with the time of each sample.
await client.write(start, { time: stamps, [dataChannel.name]: data });

const latest = await client.readLatest(["read_latest_data"], 1);
console.log({
  time: latest.time("read_latest_data").at(-1),
  data: latest.get("read_latest_data").at(-1),
});

client.close();
