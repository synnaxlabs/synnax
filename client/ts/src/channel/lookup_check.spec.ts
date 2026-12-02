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

import { createTestClient, newIndexedPair, newVirtualChannel } from "@/testutil";

const client = createTestClient();

describe("Check: a lookup gives main's answer", () => {
  it("should key the frame of a read of a key as text by the channel key", async () => {
    const [index, data] = await newIndexedPair(client);
    const start = TimeStamp.seconds(1);
    await client.write(start, { [index.key]: [start], [data.key]: [1] });
    const fr = await client.read(TimeRange.MAX, [String(data.key)]);
    expect(fr.columns).toEqual([data.key]);
  });

  it("should key the frames of a streamer opened by a key as text by the key", async () => {
    const ch = await newVirtualChannel(client);
    const streamer = await client.openStreamer([String(ch.key)]);
    try {
      const writer = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
      });
      await writer.write(ch.key, [1]);
      await writer.close();
      const fr = await streamer.read();
      expect(fr.columns).toEqual([ch.key]);
    } finally {
      streamer.close();
    }
  });
});
