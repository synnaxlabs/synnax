// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, test } from "vitest";

import { NotFoundError, UnauthorizedError } from "@/index";
import {
  createTestClient,
  newStoredChannel,
  randomSeries,
  secondsLinspace,
} from "@/testutil";

const client = createTestClient();

describe("Deleter", () => {
  test("Client - basic delete", async () => {
    const dataCh = await newStoredChannel(client);
    const data = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 10),
      [dataCh.key]: data,
    });
    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data.length).toEqual(10);
    await client.delete(dataCh.key, TimeStamp.seconds(5).range(TimeStamp.seconds(7)));

    const deletedRes = await client.read(TimeRange.MAX, dataCh.key);
    expect(deletedRes.data.length).toEqual(8);
    expect(Array.from(deletedRes)).toEqual([3, 4, 5, 6, 7, 8, 9, 10]);
  });
  test("Client - basic delete by name", async () => {
    const dataCh = await newStoredChannel(client);
    const data = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 10),
      [dataCh.key]: data,
    });
    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data.length).toEqual(10);
    await client.delete(dataCh.name, TimeStamp.seconds(5).range(TimeStamp.seconds(7)));

    const deletedRes = await client.read(TimeRange.MAX, dataCh.key);
    expect(deletedRes.data.length).toEqual(8);
    expect(Array.from(deletedRes)).toEqual([3, 4, 5, 6, 7, 8, 9, 10]);
  });
  test("Client - delete a list that mixes objects, names, and keys", async () => {
    const a = await newStoredChannel(client);
    const b = await newStoredChannel(client);
    const c = await newStoredChannel(client);
    await client.write(TimeStamp.seconds(5), {
      time: secondsLinspace(5, 3),
      [a.key]: [1, 2, 3],
      [b.key]: [4, 5, 6],
      [c.key]: [7, 8, 9],
    });
    await client.delete(
      [a, b.name, c.key],
      TimeStamp.seconds(5).range(TimeStamp.seconds(7)),
    );
    const frame = await client.read(TimeRange.MAX, [a, b, c]);
    expect(Array.from(frame.get(a.key))).toEqual([3]);
    expect(Array.from(frame.get(b.key))).toEqual([6]);
    expect(Array.from(frame.get(c.key))).toEqual([9]);
  });
  test("Client - delete key not found", async () => {
    const dataCh = await newStoredChannel(client);
    const data = randomSeries(10, dataCh.dataType);
    await client.write(TimeStamp.seconds(0), {
      time: secondsLinspace(0, 10),
      [dataCh.key]: data,
    });

    await expect(client.delete([dataCh.key, 1232], TimeRange.MAX)).rejects.toThrow(
      NotFoundError,
    );

    const res = await client.read(TimeRange.MAX, dataCh.key);
    expect(res.data).toEqual(data);
  });

  test("Client - delete with a persist only writer", async () => {
    const dataCh = await newStoredChannel(client);

    const writer = await client.openWriter({
      start: TimeStamp.seconds(12),
      channels: [dataCh.key],
      mode: "persist",
    });

    await expect(
      client.delete([dataCh.key], TimeStamp.seconds(12).range(TimeStamp.seconds(30))),
    ).rejects.toThrow(UnauthorizedError);

    await writer.close();
  });

  test("Client - delete while a writer records", async () => {
    const dataCh = await newStoredChannel(client);
    const read = async () => Array.from(await client.read(TimeRange.MAX, dataCh.key));

    const writer = await client.openWriter({
      start: TimeStamp.seconds(10),
      channels: [dataCh.key],
    });
    await writer.write({ time: secondsLinspace(10, 3), [dataCh.key]: [1, 2, 3] });
    await writer.commit();
    await expect
      .poll(async () => {
        await client.delete(dataCh.key, TimeRange.MAX);
        return await read();
      })
      .toEqual([3]);
    await writer.write({ time: TimeStamp.seconds(13), [dataCh.key]: 4 });
    await writer.commit();
    await writer.close();

    expect(await read()).toEqual([3, 4]);
  });
});
