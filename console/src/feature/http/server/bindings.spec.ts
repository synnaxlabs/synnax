// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type http, icd } from "@synnaxlabs/client";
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

const read = (channel: channel.Key, pointer: string): http.server.Read => ({
  key: String(channel),
  request: GET_DATA,
  pointer,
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
      reads: [read(1, "/a"), read(2, "/b"), read(3, "/a")],
    };
    const endpoint = (bindings: icd.ReadBinding[]): HTTP.Server.StoredEndpoint => ({
      request: GET_DATA,
      messages: [icd.readMessageZ.parse({ message: MESSAGE, bindings })],
    });
    const at = ICD.Stored.key(HTTP.Server.requestKey(GET_DATA), MESSAGE);

    it("should store every read of the request, the first read of a pointer first", () => {
      expect(HTTP.Server.storedOf(server, [endpoint([])])).toEqual({
        [at]: { channels: { "/a": 1, "/b": 2 } },
      });
    });

    it("should store the read that a message binds for its pointer", () => {
      const bound = endpoint([icd.readBindingZ.parse({ field: FIELD, channel: 3 })]);
      expect(HTTP.Server.storedOf(server, [bound])).toEqual({
        [at]: { channels: { "/a": 3, "/b": 2 } },
      });
    });

    it("should store nothing for an endpoint with another request", () => {
      const other = { ...endpoint([]), request: { ...GET_DATA, path: "/other" } };
      expect(HTTP.Server.storedOf(server, [other])).toEqual({});
    });
  });

  describe("bind", () => {
    const createPair = async (): Promise<channel.Channel[]> =>
      await client.channels.create([
        { name: uniqueName("http_a"), dataType: DataType.FLOAT64 },
        { name: uniqueName("http_b"), dataType: DataType.FLOAT64 },
      ]);

    it("should store reads, a virtual one included, and writes", async () => {
      const server = await createHTTPServer(client);
      const [a, b] = await createPair();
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
      expect(stored.reads).toEqual([read(a.key, "/a"), read(virtual.key, "/v")]);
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
      const [a, b] = await createPair();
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

    it("should replace the stored write of the whole message with that of a field", async () => {
      const [a] = await createPair();
      const post: HTTP.Server.Request = { ...GET_DATA, method: "POST" };
      const server = await createHTTPServer(client, {
        writes: [{ key: String(a.key), request: post, channel: a.key }],
      });
      expect(HTTP.Server.storedWrites(server)).toEqual({ "POST /data#": a.key });
      const write = { request: post, channel: a.key, field: FIELD };
      await HTTP.Server.bind(client, server, [], [write]);
      const { writes } = await client.http.servers.retrieve({ key: server.key });
      expect(writes).toEqual([{ key: String(a.key), ...write }]);
    });

    it("should rebind a channel from a stale copy of the server", async () => {
      const stale = await createHTTPServer(client);
      const [a] = await createPair();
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
      expect(stored.reads).toEqual([read(a.key, "/b")]);
    });

    it("should swap the pointers of two stored reads", async () => {
      const [a, b] = await createPair();
      const server = await createHTTPServer(client, {
        reads: [read(a.key, "/a"), read(b.key, "/b")],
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
      expect(reads).toEqual([read(a.key, "/b"), read(b.key, "/a")]);
    });

    it("should keep the first read of a request and pointer", async () => {
      const [a, b] = await createPair();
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
      expect(reads).toEqual([read(a.key, "/a")]);
    });
  });
});
