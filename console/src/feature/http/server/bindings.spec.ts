// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, http, icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { DataType } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";
import { createHTTPServer } from "@/feature/http/testutil";
import { ICD } from "@/platform/icd";

const client = createTestClient();

const MESSAGE = "4d2c8a1e-6b3f-4e7a-9d0c-1f5b8e2a7c4d";
const FIELD = "9a7e3c1b-2d4f-4a6e-8b0c-3e5f7a9c1d2b";

const GET_DATA: HTTP.Server.Request = { method: "GET", path: "/data", query: [] };

const read = (
  channel: channel.Key,
  pointer: string,
  index: channel.Key,
): http.server.Read => ({
  key: String(channel),
  request: GET_DATA,
  pointer,
  index,
  channel,
});

describe("HTTP.Server bindings", () => {
  describe("requestKey", () => {
    it("should give one key to requests that differ only in slashes and order", () => {
      const a = HTTP.Server.requestKey({
        method: "GET",
        path: "data",
        query: [
          { parameter: "b", value: "2" },
          { parameter: "a", value: "1" },
        ],
      });
      const b = HTTP.Server.requestKey({
        method: "GET",
        path: "//data",
        query: [
          { parameter: "a", value: "1" },
          { parameter: "b", value: "2" },
        ],
      });
      expect(a).toBe(b);
      expect(HTTP.Server.requestKey({ ...GET_DATA, method: "POST" })).not.toBe(
        HTTP.Server.requestKey(GET_DATA),
      );
    });
  });

  describe("storedOf", () => {
    const server = {
      reads: [read(1, "/a", 10), read(2, "/b", 20), read(3, "/a", 20)],
    };
    const endpoint = (bindings: icd.ReadBinding[]) => ({
      ...http.readEndpointZ.parse({ path: "/data" }),
      messages: [icd.readMessageZ.parse({ message: MESSAGE, bindings })],
    });
    const at = ICD.Stored.key(HTTP.Server.requestKey(GET_DATA), MESSAGE);

    it("should store the reads on the index of the first read of the request", () => {
      expect(HTTP.Server.storedOf(server, [endpoint([])])).toEqual({
        [at]: { index: 10, channels: { "/a": 1 } },
      });
    });

    it("should store the reads on the index of the first read that a message binds", () => {
      const bound = endpoint([icd.readBindingZ.parse({ field: FIELD, channel: 2 })]);
      expect(HTTP.Server.storedOf(server, [bound])).toEqual({
        [at]: { index: 20, channels: { "/b": 2, "/a": 3 } },
      });
    });

    it("should store nothing for an endpoint with another request", () => {
      const other = { ...endpoint([]), path: "/other" };
      expect(HTTP.Server.storedOf(server, [other])).toEqual({});
    });
  });

  describe("bind", () => {
    const createIndexed = async (): Promise<channel.Channel[]> => {
      const time = await client.channels.create({
        name: uniqueName("http_time"),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      return await client.channels.create([
        { name: uniqueName("http_a"), dataType: DataType.FLOAT64, index: time.key },
        { name: uniqueName("http_b"), dataType: DataType.FLOAT64, index: time.key },
      ]);
    };

    it("should store reads with their index and writes", async () => {
      const server = await createHTTPServer(client);
      const [a, b] = await createIndexed();
      const virtual = await client.channels.create({
        name: uniqueName("http_virtual"),
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      await HTTP.Server.bind(
        client,
        server,
        [
          { request: GET_DATA, pointer: "/a", channel: a.key },
          { request: GET_DATA, pointer: "/v", channel: virtual.key },
        ],
        [{ request: { ...GET_DATA, method: "PUT" }, channel: b.key, field: FIELD }],
      );
      const stored = await client.http.servers.retrieve({ key: server.key });
      expect(stored.reads).toEqual([read(a.key, "/a", a.index)]);
      expect(stored.writes).toEqual([
        {
          key: String(b.key),
          request: { ...GET_DATA, method: "PUT" },
          channel: b.key,
          field: FIELD,
        },
      ]);
      expect(HTTP.Server.storedWrites(stored)).toEqual({
        [`${HTTP.Server.writeAddress("PUT", GET_DATA.path)}#${FIELD}`]: b.key,
      });
    });

    it("should replace the stored write of the same request and field", async () => {
      const server = await createHTTPServer(client);
      const [a, b] = await createIndexed();
      const put: HTTP.Server.Request = { ...GET_DATA, method: "PUT" };
      await HTTP.Server.bind(
        client,
        server,
        [],
        [{ request: put, channel: a.key, field: FIELD }],
      );
      const first = await client.http.servers.retrieve({ key: server.key });
      await HTTP.Server.bind(
        client,
        first,
        [],
        [{ request: { ...put, path: "data" }, channel: b.key, field: FIELD }],
      );
      const stored = await client.http.servers.retrieve({ key: server.key });
      expect(stored.writes.map(({ channel }) => channel)).toEqual([b.key]);
      expect(HTTP.Server.storedWrites(stored)).toEqual({
        [`${HTTP.Server.writeAddress("PUT", "data")}#${FIELD}`]: b.key,
      });
    });

    it("should rebind a channel from a stale copy of the server", async () => {
      const stale = await createHTTPServer(client);
      const [a] = await createIndexed();
      await HTTP.Server.bind(
        client,
        stale,
        [{ request: GET_DATA, pointer: "/a", channel: a.key }],
        [],
      );
      await HTTP.Server.bind(
        client,
        stale,
        [{ request: GET_DATA, pointer: "/b", channel: a.key }],
        [],
      );
      const stored = await client.http.servers.retrieve({ key: stale.key });
      expect(stored.reads).toEqual([read(a.key, "/b", a.index)]);
    });

    it("should swap the pointers of two stored reads", async () => {
      const [a, b] = await createIndexed();
      const server = await createHTTPServer(client, {
        reads: [read(a.key, "/a", a.index), read(b.key, "/b", b.index)],
      });
      await HTTP.Server.bind(
        client,
        server,
        [
          { request: GET_DATA, pointer: "/b", channel: a.key },
          { request: GET_DATA, pointer: "/a", channel: b.key },
        ],
        [],
      );
      const { reads } = await client.http.servers.retrieve({ key: server.key });
      expect(reads).toEqual([read(a.key, "/b", a.index), read(b.key, "/a", b.index)]);
    });

    it("should keep the first read of a request and pointer", async () => {
      const [a, b] = await createIndexed();
      const server = await createHTTPServer(client);
      await HTTP.Server.bind(
        client,
        server,
        [
          { request: GET_DATA, pointer: "/a", channel: a.key },
          { request: GET_DATA, pointer: "/a", channel: b.key },
        ],
        [],
      );
      const { reads } = await client.http.servers.retrieve({ key: server.key });
      expect(reads).toEqual([read(a.key, "/a", a.index)]);
    });
  });
});
