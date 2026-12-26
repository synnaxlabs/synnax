// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import { createTestClient, newStoredChannel, newVirtualChannel } from "@/testutil";

const client = createTestClient();

// Text that spells the key of a channel. The Core reads text as a path only, so none of
// it finds the channel.
const KEY_TEXTS = [
  { name: "the decimal text of a key", text: (k: number) => String(k) },
  { name: "a zero-led text of a key", text: (k: number) => `00${k}` },
];

describe.each(KEY_TEXTS)("Check: a lookup by $name", ({ text }) => {
  it("should refuse a read, alone and beside a channel it finds", async () => {
    const [other, data] = await Promise.all([
      newStoredChannel(client),
      newStoredChannel(client),
    ]);
    const start = TimeStamp.seconds(1);
    await client.write(start, { time: [start], [data.key]: [1] });
    const ref = text(data.key);
    for (const lookups of [[ref], [other.key, ref]]) {
      const read = client.read(TimeRange.MAX, lookups);
      await expect(read).rejects.toThrow(NotFoundError);
      await expect(read).rejects.toThrow(`${ref} does not exist`);
    }
    const byKey = await client.read(TimeRange.MAX, [data.key]);
    expect(Array.from(byKey.get(data.key))).toEqual([1]);
  });

  it("should refuse a streamer and a writer", async () => {
    const ch = await newVirtualChannel(client);
    const ref = text(ch.key);
    const streamer = client.openStreamer([ref]);
    await expect(streamer).rejects.toThrow(NotFoundError);
    await expect(streamer).rejects.toThrow(`${ref} does not exist`);
    const writer = client.openWriter({ start: TimeStamp.now(), channels: [ref] });
    await expect(writer).rejects.toThrow(NotFoundError);
    await expect(writer).rejects.toThrow(`${ref} does not exist`);
  });
});
