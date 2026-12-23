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

const parameter = (
  name: string,
  location: icd.HTTPParameterLocation,
  fallback?: string,
): icd.HTTPParameter => icd.httpParameterZ.parse({ name, location, default: fallback });

const value = (field: string, text: string): icd.WriteBinding => ({
  type: "value",
  field,
  value: { type: "string", value: text },
});

describe("HTTP.Server bindings", () => {
  describe("requestOf", () => {
    it("should send a GET request with an empty path for no HTTP request", () => {
      expect(HTTP.Server.requestOf(undefined)).toEqual({
        method: "GET",
        path: "",
        query: [],
      });
      expect(HTTP.Server.requestOf({ http: undefined })).toEqual({
        method: "GET",
        path: "",
        query: [],
      });
    });

    it("should fill each path parameter and send each query parameter in order", () => {
      const id = parameter("id", "path");
      const page = parameter("page", "query", "1");
      const sort = parameter("sort", "query");
      const sent = icd.httpRequestZ.parse({
        method: "POST",
        path: "/items/{id}/{id}",
        parameters: [sort, id, page],
      });
      expect(
        HTTP.Server.requestOf({ http: sent }, [
          value(id.key, "7"),
          value(sort.key, ""),
        ]),
      ).toEqual({
        method: "POST",
        path: "/items/7/7",
        query: [
          { parameter: "sort", value: "" },
          { parameter: "page", value: "1" },
        ],
      });
    });

    it("should fill each path parameter as one segment, as the Driver encodes it", () => {
      const unit = parameter("unit", "path");
      const sent = icd.httpRequestZ.parse({
        path: "/units/{unit}/status{other}",
        parameters: [unit],
      });
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(unit.key, "pump 1/a%")]).path,
      ).toBe("/units/pump%201%2Fa%25/status{other}");
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(unit.key, "-._~!$&'()*+,;=:@é")])
          .path,
      ).toBe("/units/-._~!$&'()*+,;=:@%C3%A9/status{other}");
    });

    it("should leave out parameters with no value and headers", () => {
      const sent = icd.httpRequestZ.parse({
        path: "/items/{id}",
        parameters: [
          parameter("id", "path"),
          parameter("page", "query"),
          parameter("Accept", "header", "text/plain"),
        ],
      });
      expect(HTTP.Server.requestOf({ http: sent })).toEqual({
        method: "GET",
        path: "/items/{id}",
        query: [],
      });
    });

    it("should take the value of a binding over the default", () => {
      const page = parameter("page", "query", "1");
      const sent = icd.httpRequestZ.parse({ path: "/a", parameters: [page] });
      expect(
        HTTP.Server.requestOf({ http: sent }, [value(page.key, "2")]).query,
      ).toEqual([{ parameter: "page", value: "2" }]);
    });
  });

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

    it("should store reads, a virtual one included, and writes", async () => {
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
      expect(stored.reads).toEqual([read(a.key, "/b")]);
    });

    it("should swap the pointers of two stored reads", async () => {
      const [a, b] = await createIndexed();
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
      expect(reads).toEqual([read(a.key, "/a")]);
    });
  });
});
