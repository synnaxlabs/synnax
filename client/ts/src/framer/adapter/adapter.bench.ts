// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { allocSuiteAsync } from "@synnaxlabs/bench";
import { DataType, Series } from "@synnaxlabs/x";
import { test } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { type ChannelRetriever, WriteAdapter } from "@/framer/adapter";
import { createKeys } from "@/framer/testutil";

const CHANNELS = 10;
const SAMPLES = 100;

const keys = createKeys(CHANNELS);
const payloads: channel.Payload[] = keys.map((key) =>
  channel.payloadZ.parse({
    key,
    name: `ch_${key}`,
    dataType: DataType.FLOAT32.toString(),
  }),
);

const retrieveChannels: ChannelRetriever = async (lookups) =>
  lookups.map(
    (l) => payloads.find((p) => l === p.key || l === p.handle) as channel.Payload,
  );

const adapter = await WriteAdapter.open(
  retrieveChannels,
  payloads.map((p) => p.handle),
);

const data = new Float32Array(SAMPLES);
const record: Record<string, Float32Array> = Object.fromEntries(
  payloads.map((p) => [p.handle, data]),
);
const values: Record<string, number> = Object.fromEntries(
  payloads.map((p, i) => [p.handle, i]),
);
const keyedFrame = new framer.Frame(
  keys,
  keys.map(() => new Series({ data, dataType: DataType.FLOAT32 })),
);

// The writer calls adapt on every write; a name-keyed record is the common
// ergonomic path in control code.
test("write adapt", async ({ bench }) => {
  await bench.compare(
    bench("record by name", async () => {
      await adapter.adapt(record);
    }),
    bench("record of single values", async () => {
      await adapter.adapt(values);
    }),
    bench("frame by key", async () => {
      await adapter.adapt(keyedFrame);
    }),
    bench("adapt + encode record", async () => {
      adapter.encode(await adapter.adapt(record));
    }),
  );
});

await allocSuiteAsync("write adapt 10ch x 100smp", [
  [
    "record by name",
    async () => {
      await adapter.adapt(record);
    },
  ],
  [
    "adapt + encode record",
    async () => void adapter.encode(await adapter.adapt(record)),
  ],
]);
