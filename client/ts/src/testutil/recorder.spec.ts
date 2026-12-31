// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, Series, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { createTestClient, recordStream } from "@/testutil";

const client = createTestClient();

const createChannel = async (dataType: DataType): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType, virtual: true });

const write = async (ch: channel.Channel, data: Series): Promise<void> => {
  await using writer = await client.openWriter({
    start: TimeStamp.now(),
    channels: ch.key,
  });
  await writer.write(ch.key, data);
};

describe("recordStream", () => {
  describe("check", () => {
    it("should return the value of a poll that passes", async () => {
      const stream = await recordStream(client);
      expect(await stream.check(Promise.resolve(5))).toBe(5);
    });

    it("should add the report to a failed poll and throw the same error", async () => {
      const stream = await recordStream(client);
      const poll = expect.poll(() => 1, { timeout: 50, interval: 10 }).toBe(2);
      const caught = await stream.check(poll).catch((e: unknown) => e);
      expect(caught).toBeInstanceOf(Error);
      const { message } = caught as Error;
      expect(message).toContain("expected 1 to be 2");
      expect(message).toContain("change stream report (times from poll start):");
      expect(message).toContain("connection: variant=");
    });

    it("should rethrow the same error object", async () => {
      const stream = await recordStream(client);
      const error = new Error("poll failed");
      await expect(stream.check(Promise.reject(error))).rejects.toBe(error);
      expect(error.message).toMatch(/^poll failed\nchange stream report/);
    });
  });

  describe("side stream", () => {
    it("should log a frame on a given channel with only the key of a JSON sample", async () => {
      const ch = await createChannel(DataType.JSON);
      const stream = await recordStream(client, [ch.handle]);
      await write(
        ch,
        new Series({
          data: [{ key: "k1", secret: "hidden" }],
          dataType: DataType.JSON,
        }),
      );
      await expect.poll(stream.report).toContain(`frame ${ch.handle} ["k1"]`);
      expect(await stream.report()).not.toContain("hidden");
    });

    it("should log a frame of bigint samples", async () => {
      const ch = await createChannel(DataType.UINT64);
      const stream = await recordStream(client, [ch.handle]);
      await write(ch, new Series({ data: new BigUint64Array([7n, 8n]) }));
      await expect.poll(stream.report).toContain(`frame ${ch.handle} [7n, 8n]`);
      expect(await stream.report()).not.toContain("side stream failed");
    });
  });
});
