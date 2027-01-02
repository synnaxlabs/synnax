// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Synnax, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/client";

// This example demonstrates the basics of reading and writing data from a channel in
// Synnax. We'll write a sine wave of data to a channel and then read it back.

// Connect to a locally running, insecure Synnax cluster. If your connection parameters
// are different, enter them here.
const client = new Synnax({
  host: "localhost",
  port: 9090,
  username: "synnax",
  password: "synnax-test-password",
  insecure: true,
});

// Create a channel that will be used to store our data.
const dataChannel = await client.channels.create(
  {
    name: "basic_read_write_data",
    dataType: DataType.FLOAT32,
  },
  { retrieveIfNameExists: true },
);

const N_SAMPLES = 5000;

// We'll start our write at the current time. A second run reuses the same channel, so if
// an earlier run wrote data that ends after now, start one period after that data
// instead. Writing over stored data fails.
const PERIOD = TimeSpan.milliseconds(1);
let start = TimeStamp.now();
const stored = await client.readLatest([dataChannel.name], 1);
const lastTime = stored.time(dataChannel.name).as("bigint").at(-1);
if (lastTime != null) start = TimeStamp.max(start, new TimeStamp(lastTime).add(PERIOD));

// Space the N_SAMPLES timestamps one period apart.
const time = BigInt64Array.from({ length: N_SAMPLES }, (_, i) =>
  start.add(PERIOD.mult(i)).valueOf(),
);

// Generate a sine wave for N_SAMPLES.
const data = Float32Array.from({ length: N_SAMPLES }, (_, i) => Math.sin(i / 100));

// Write the data to the channel, with the time of each sample. Notice how we align the
// write with the 'start' timestamp.
await client.write(start, { time, [dataChannel.name]: data });

// Define the time range to read the data back from
const tr = new TimeRange(start, start.add(PERIOD.mult(N_SAMPLES)));

// Read the data back. The frame holds the samples and their times.
const frame = await client.read(tr, [dataChannel.name]);
const readTime = frame.time(dataChannel.name);
const readData = frame.get(dataChannel.name);

// Print out some information.
console.log({
  firstTimestamp: readTime.at(0),
  firstData: readData.at(0),
  lastTimestamp: readTime.at(N_SAMPLES - 1),
  lastData: readData.at(N_SAMPLES - 1),
  returnLength: readData.length,
});

// Make sure to close the client when you're done.
client.close();
