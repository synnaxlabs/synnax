// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Samples } from "@/components/sdks/SDKShowcase";

// -- Stream --

const pyStream = `import synnax as sy

client = sy.Synnax()

with client.open_streamer(
    ["temperature", "pressure"],
) as s:
    for frame in s:
        print(frame)`;

const tsStream = `import Synnax from "@synnaxlabs/client";

const client = new Synnax();

const streamer = await client.openStreamer(
    ["temperature", "pressure"],
);
for await (const frame of streamer) {
    console.log(frame);
}`;

// -- Write --

const pyWrite = `import synnax as sy

client = sy.Synnax()

with client.open_writer(
    sy.Timestamp.now(),
    ["time", "sensor"],
) as w:
    w.write({
        "time": sy.Timestamp.now(),
        "sensor": 25.3,
    })
    w.commit()`;

const tsWrite = `import Synnax, { TimeStamp } from "@synnaxlabs/client";

const client = new Synnax();

const writer = await client.openWriter({
    start: TimeStamp.now(),
    channels: ["time", "sensor"],
});
await writer.write({
    time: TimeStamp.now(),
    sensor: 25.3,
});
await writer.commit();
await writer.close();`;

// -- Read --

const pyRead = `import synnax as sy

client = sy.Synnax()

data = client.read(
    sy.TimeRange(start, end),
    ["temperature", "pressure"],
)
print(data.to_df())`;

const tsRead = `import Synnax from "@synnaxlabs/client";

const client = new Synnax();

const data = await client.read(
    start.range(end),
    ["temperature", "pressure"],
);
console.log(data.at(-1));`;

/** The source of each operation's sample in each language. */
export const SOURCES: Samples = {
  python: { stream: pyStream, write: pyWrite, read: pyRead },
  typescript: { stream: tsStream, write: tsWrite, read: tsRead },
};
