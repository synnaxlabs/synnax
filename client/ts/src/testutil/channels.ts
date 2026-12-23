// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeDataType, DataType, id } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import type Synnax from "@/client";
import { group } from "@/group";
import type { RequestCount, spyOnSend } from "@/testutil/client";

/** @returns a new channel of dataType whose samples the Core stores. */
export const newStoredChannel = async (
  client: Synnax,
  dataType: DataType = DataType.FLOAT64,
): Promise<channel.Channel> =>
  await client.channels.create({ name: id.create(), dataType });

/**
 * Creates channels as an earlier release made them, with index channels. The client no
 * longer makes such channels, so this sends them to the Core itself.
 */
export const createOldChannels = async (
  client: Synnax,
  channels: Array<
    { name: string; dataType: CrudeDataType } & Partial<
      Omit<channel.Payload, "name" | "dataType">
    >
  >,
  field: "transport" = "transport",
): Promise<channel.Channel[]> => {
  const { channels: created } = await client[field].unary.send(
    "/channel/create",
    {
      channels: channels.map((ch) => ({ ...ch, dataType: new DataType(ch.dataType) })),
      retrieveIfNameExists: false,
    },
    z.object({
      channels: channel.payloadZ.array(),
      retrieveIfNameExists: z.boolean(),
    }),
    z.object({ channels: channel.payloadZ.array() }),
  );
  return await Promise.all(
    created.map(async ({ key }) => await client.channels.retrieve(key)),
  );
};

/**
 * @returns an index channel and a data channel of dataType that it indexes, as an
 * earlier release made them. Use it only in a spec of such channels.
 */
export const newIndexedPair = async (
  client: Synnax,
  dataType: DataType = DataType.FLOAT64,
): Promise<[channel.Channel, channel.Channel]> => {
  const [index] = await createOldChannels(client, [
    { name: id.create(), dataType: DataType.TIMESTAMP, isIndex: true },
  ]);
  const [data] = await createOldChannels(client, [
    { name: id.create(), dataType, index: index.key },
  ]);
  return [index, data];
};

/**
 * @returns the output channel of a new calculation that runs expression. The output
 * takes name when given.
 */
export const newCalculatedChannel = async (
  client: Synnax,
  expression: string,
  name: string = id.create(),
): Promise<channel.Channel> => {
  const { output } = await client.calculations.create({ name, expression });
  return await client.channels.retrieve(output);
};

/** @returns a new virtual channel, in folder when given, or at the top. */
export const newVirtualChannel = async (
  client: Synnax,
  folder?: group.Group,
): Promise<channel.Channel> => {
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT64,
    virtual: true,
    group: folder?.key,
  });
  return ch;
};

/** @returns a new channel folder, in parent when given, or at the top. */
export const createChannelGroup = async (
  client: Synnax,
  parent?: group.Group,
): Promise<group.Group> =>
  await client.groups.create(
    parent == null
      ? { name: id.create(), scope: "channel" }
      : { name: id.create(), parent: group.resourceID(parent.key) },
  );

export const newVirtualBoolChannel = async (
  client: Synnax,
): Promise<channel.Channel> => {
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.BOOLEAN,
    virtual: true,
  });
  return ch;
};

/** @returns whether a request is a client's fetch of the built-in channel keys. */
export const isBuiltinsFetch = (target: string, req: unknown): boolean =>
  target === "/channel/retrieve" &&
  (req as channel.RetrieveRequest).where?.builtin?.eq === true;

/**
 * @returns whether a request is a channel retrieve by key that names one of keys. A
 * client fetches in one request each channel that it reads within a few milliseconds,
 * so the request can name other keys too.
 */
export const isRetrieveOf = (
  target: string,
  req: unknown,
  keys: channel.Key[],
): boolean =>
  target === "/channel/retrieve" &&
  (channel.retrieveRequestZ
    .parse(req)
    .where?.key?.in?.some((key) => keys.includes(key)) ??
    false);

/**
 * @returns the response of each fetch of the built-in channel keys that send saw, in
 * the order the client sent them.
 */
export const builtinsFetches = (
  send: ReturnType<typeof spyOnSend>,
): Promise<unknown>[] =>
  send.mock.calls.flatMap(([target, req], i) =>
    isBuiltinsFetch(target, req)
      ? [send.mock.results[i].value as Promise<unknown>]
      : [],
  );

/**
 * @returns the channel retrieves in count that can name one of keys: each one not by
 * key, and each one by key that names one of them. A client fetches a channel that it
 * does not hold when another spec file renames or moves it, so a retrieve of other keys
 * alone does not count.
 * @throws {CacheReconciledError} where {@link RequestCount.to} does.
 */
export const retrievesOf = (count: RequestCount, keys: channel.Key[]): unknown[] =>
  count.to("/channel/retrieve").filter((req) => {
    const named = channel.retrieveRequestZ.parse(req).where?.key?.in;
    return named == null || named.some((key) => keys.includes(key));
  });

/** Counts the writes to the key, echoes that leave its record as it was included. */
export const countWrites = (
  store: channel.Client["store"],
  key: channel.Key,
): { count: () => number; release: () => void } => {
  let count = 0;
  const release = store.hold({
    held: () => [key],
    written: (keys) => {
      if (keys.includes(key)) count++;
    },
  });
  return { count: () => count, release };
};
