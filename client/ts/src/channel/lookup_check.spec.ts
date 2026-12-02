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

// Each form of a key as text that the Core reads as the key, and whether a frame labels
// the channel by its key. Only the key's own decimal form does; other text labels as
// given.
const KEY_TEXTS = [
  { text: (k: number) => String(k), byKey: true },
  { text: (k: number) => `00${k}`, byKey: false },
];

describe.each(KEY_TEXTS)(
  "Check: a lookup gives main's answer (%#)",
  ({ text, byKey }) => {
    it("should label the frame of a read of a key as text as the rule says", async () => {
      const [index, data] = await newIndexedPair(client);
      const start = TimeStamp.seconds(1);
      await client.write(start, { [index.key]: [start], [data.key]: [1] });
      const ref = text(data.key);
      const label = byKey ? data.key : ref;
      const fr = await client.read(TimeRange.MAX, [ref]);
      expect(fr.columns).toEqual([label]);
      expect(fr.get(label).length).toEqual(1);
    });

    it("should label the frames of a streamer opened by a key as text as the rule says", async () => {
      const ch = await newVirtualChannel(client);
      const ref = text(ch.key);
      const streamer = await client.openStreamer([ref]);
      try {
        const writer = await client.openWriter({
          start: TimeStamp.now(),
          channels: [ch.key],
        });
        await writer.write(ch.key, [1]);
        await writer.close();
        const fr = await streamer.read();
        expect(fr.columns).toEqual([byKey ? ch.key : ref]);
      } finally {
        streamer.close();
      }
    });
  },
);
