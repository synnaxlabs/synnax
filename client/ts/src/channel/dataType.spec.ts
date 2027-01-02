// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { createTestClient, newCalculatedChannel } from "@/testutil";

describe("data type", () => {
  it("should change the data type of a channel through a set", async () => {
    const client = createTestClient({ cache: false });
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.dispatch(
      ch.key,
      channel.set({ path: ["data_type"], value: DataType.FLOAT64.toString() }),
    );
    expect(client.channels.store.get(ch.key)?.dataType).toEqual(DataType.FLOAT64);
    expect((await client.channels.retrieve(ch.key)).dataType).toEqual(DataType.FLOAT64);
  });

  it("should write the new data type to a writer opened after the change", async () => {
    const client = createTestClient();
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.dispatch(
      ch.key,
      channel.set({ path: ["data_type"], value: DataType.STRING.toString() }),
    );
    await using streamer = await client.openStreamer(ch.key);
    await using writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: ch.key,
    });
    await writer.write(ch.key, ["open"]);
    const series = (await streamer.read()).get(ch.key);
    expect(series.dataType).toEqual(DataType.STRING);
    expect(Array.from(series)).toEqual(["open"]);
  });

  it("should refuse a change of the data type of a calculated channel", async () => {
    const client = createTestClient({ cache: false });
    const ch = await newCalculatedChannel(client, "return 1");
    await expect(
      client.channels.dispatch(
        ch.key,
        channel.set({ path: ["data_type"], value: DataType.STRING.toString() }),
      ),
    ).rejects.toThrow(
      `cannot change the data type of calculated channel "${ch.handle}"`,
    );
    expect((await client.channels.retrieve(ch.key)).dataType).toEqual(ch.dataType);
  });
});
