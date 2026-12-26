// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";

const { Request } = HTTP.Task;

const createParameter = (
  name: string,
  location: icd.HTTPParameterLocation,
  fallback?: string,
): icd.HTTPParameter => icd.httpParameterZ.parse({ name, location, default: fallback });

const createValue = (field: string, value: string): icd.WriteBinding => ({
  type: "value",
  field,
  value: { type: "string", value },
});

const createMessage = (
  name: string,
  http?: Partial<icd.HTTPRequest>,
  replies: icd.MessageKey[] = [],
): icd.Message =>
  icd.messageZ.parse({
    name,
    payload: { format: "json" },
    replies,
    http: http == null ? undefined : icd.httpRequestZ.parse(http),
  });

describe("HTTP.Task.Request", () => {
  describe("names", () => {
    it("should name a request, its reply, and its endpoint as the Core does", () => {
      const line = { method: "GET", path: "/a" } as const;
      expect(Request.messageName(line)).toBe("GET /a");
      expect(Request.replyName(line)).toBe("GET /a response");
      expect(Request.endpointName(line)).toBe("endpoint GET /a");
    });

    it("should name a request with an empty path after its method", () => {
      const line = { method: "POST", path: "" } as const;
      expect(Request.messageName(line)).toBe("POST");
      expect(Request.replyName(line)).toBe("POST response");
      expect(Request.endpointName(line)).toBe("new POST endpoint");
    });
  });

  describe("sendsBody", () => {
    it("should send no body for GET, HEAD, and DELETE", () => {
      expect(Request.sendsBody("GET")).toBe(false);
      expect(Request.sendsBody("HEAD")).toBe(false);
      expect(Request.sendsBody("DELETE")).toBe(false);
      expect(Request.sendsBody("POST")).toBe(true);
      expect(Request.sendsBody("PATCH")).toBe(true);
    });
  });

  describe("entriesOf", () => {
    it("should list the parameters of one location with their values", () => {
      const accept = createParameter("Accept", "header", "text/plain");
      const key = createParameter("X-Key", "header");
      const page = createParameter("page", "query");
      const message = createMessage("GET /a", { parameters: [accept, page, key] });
      expect(
        Request.entriesOf(message, [createValue(key.key, "abc")], "header"),
      ).toEqual([
        { key: accept.key, name: "Accept", value: undefined, default: "text/plain" },
        { key: key.key, name: "X-Key", value: "abc", default: undefined },
      ]);
    });
  });

  describe("setRows", () => {
    const accept = createParameter("Accept", "header", "text/plain");
    const page = createParameter("page", "query");
    const edit = {
      http: icd.httpRequestZ.parse({ parameters: [accept, page] }),
      bindings: [createValue(page.key, "1")],
    };

    it("should rename a parameter and bind its value", () => {
      const next = Request.setRows(edit, "header", [
        { name: "Content-Type", value: "text/csv" },
      ]);
      expect(next.http.parameters).toEqual([{ ...accept, name: "Content-Type" }, page]);
      expect(next.bindings).toEqual([
        createValue(page.key, "1"),
        createValue(accept.key, "text/csv"),
      ]);
    });

    it("should make an open parameter and a binding for a typed row", () => {
      const next = Request.setRows(edit, "query", [
        { name: "page", value: "1" },
        { name: "limit", value: "10" },
      ]);
      expect(next.http.parameters).toHaveLength(3);
      const added = next.http.parameters[2];
      expect(added).toMatchObject({ name: "limit", location: "query" });
      expect(added.default).toBeUndefined();
      expect(next.bindings).toEqual([
        createValue(page.key, "1"),
        createValue(added.key, "10"),
      ]);
    });

    it("should send the default of a parameter whose value is cleared", () => {
      const bound = {
        ...edit,
        bindings: [...edit.bindings, createValue(accept.key, "text/csv")],
      };
      const next = Request.setRows(bound, "header", [{ name: "Accept", value: "" }]);
      expect(next.bindings).toEqual([createValue(page.key, "1")]);
    });

    it("should unbind a cleared value of a parameter with no default, which the request then does not send", () => {
      const next = Request.setRows(edit, "query", [{ name: "page", value: "" }]);
      expect(next.bindings).toEqual([]);
    });

    it("should make an open parameter with no binding for a row with no value", () => {
      const next = Request.setRows(edit, "header", [
        { name: "Accept", value: "" },
        { name: "X-Key", value: "" },
      ]);
      expect(next.http.parameters[2]).toMatchObject({
        name: "X-Key",
        location: "header",
      });
      expect(next.bindings).toEqual([createValue(page.key, "1")]);
    });

    describe("a parameter bound to an empty value", () => {
      const flag = createParameter("flag", "query");
      const empty = {
        http: icd.httpRequestZ.parse({ parameters: [page, flag] }),
        bindings: [createValue(page.key, "1"), createValue(flag.key, "")],
      };

      it("should keep its empty binding on an edit of another row", () => {
        const next = Request.setRows(empty, "query", [
          { name: "page", value: "2" },
          { name: "flag", value: "" },
        ]);
        expect(next.bindings).toEqual([
          createValue(page.key, "2"),
          createValue(flag.key, ""),
        ]);
      });

      it("should bind a typed value, and bind nothing once the value is cleared again", () => {
        const typed = Request.setRows(empty, "query", [
          { name: "page", value: "1" },
          { name: "flag", value: "x" },
        ]);
        expect(typed.bindings).toEqual([
          createValue(page.key, "1"),
          createValue(flag.key, "x"),
        ]);
        const cleared = Request.setRows(
          { ...empty, bindings: typed.bindings },
          "query",
          [
            { name: "page", value: "1" },
            { name: "flag", value: "" },
          ],
        );
        expect(cleared.bindings).toEqual([createValue(page.key, "1")]);
      });

      it("should keep its binding on a rename of its row", () => {
        const next = Request.setRows(empty, "query", [
          { name: "page", value: "1" },
          { name: "on", value: "" },
        ]);
        expect(next.http.parameters).toEqual([page, { ...flag, name: "on" }]);
        expect(next.bindings).toEqual(empty.bindings);
      });
    });
  });

  describe("removeParameter", () => {
    it("should remove a parameter and its binding", () => {
      const page = createParameter("page", "query");
      const sort = createParameter("sort", "query");
      const next = Request.removeParameter(
        {
          http: icd.httpRequestZ.parse({ parameters: [page, sort] }),
          bindings: [createValue(page.key, "1"), createValue(sort.key, "asc")],
        },
        page.key,
      );
      expect(next.http.parameters).toEqual([sort]);
      expect(next.bindings).toEqual([createValue(sort.key, "asc")]);
    });
  });

  describe("typeValue", () => {
    it("should bind a typed value in the place of the prior binding", () => {
      const id = createParameter("id", "path");
      const other = createValue("other", "x");
      expect(Request.typeValue([createValue(id.key, "1"), other], id, "2")).toEqual([
        createValue(id.key, "2"),
        other,
      ]);
    });

    it("should unbind an empty value of a parameter with a default", () => {
      const id = createParameter("id", "path", "7");
      expect(Request.typeValue([createValue(id.key, "1")], id, "")).toEqual([]);
    });

    it("should unbind an empty value of a parameter with no default", () => {
      const id = createParameter("id", "path");
      expect(Request.typeValue([createValue(id.key, "1")], id, "")).toEqual([]);
    });

    it("should keep the binding of a value that the parameter shows now", () => {
      const id = createParameter("id", "path");
      const bindings = [createValue(id.key, "")];
      expect(Request.typeValue(bindings, id, "")).toBe(bindings);
    });
  });

  describe("createRequest", () => {
    it("should make a request message with a number when its name is taken", () => {
      const reply = createMessage("GET response");
      const message = Request.createRequest(
        { method: "GET", path: "" },
        [createMessage("GET")],
        [reply.key],
      );
      expect(message).toMatchObject({
        name: "GET 2",
        replies: [reply.key],
        http: { method: "GET", path: "", parameters: [], idempotent: false },
        payload: { format: "text", prefix: "", fields: [] },
      });
    });
  });

  describe("renames", () => {
    it("should rename a request and its replies that follow its line", () => {
      const reply = createMessage("GET response");
      const request = createMessage("GET", { path: "" }, [reply.key]);
      const names = Request.renames([request, reply], request, {
        method: "GET",
        path: "/a",
      });
      expect(names).toEqual(
        new Map([
          [request.key, "GET /a"],
          [reply.key, "GET /a response"],
        ]),
      );
    });

    it("should keep a number on a new name that another message has", () => {
      const taken = createMessage("POST /a");
      const reply = createMessage("POST /b response 2");
      const request = createMessage("POST /b 3", { method: "POST", path: "/b" }, [
        reply.key,
      ]);
      const names = Request.renames([taken, request, reply], request, {
        method: "POST",
        path: "/a",
      });
      expect(names).toEqual(
        new Map([
          [request.key, "POST /a 2"],
          [reply.key, "POST /a response"],
        ]),
      );
    });

    it("should keep the names that a user gave", () => {
      const reply = createMessage("Status");
      const request = createMessage("Poll", { path: "/a" }, [reply.key]);
      const names = Request.renames([request, reply], request, {
        method: "GET",
        path: "/b",
      });
      expect(names.size).toBe(0);
    });
  });

  describe("body", () => {
    const none = icd.payloadZ.parse({ format: "text" });

    it("should give the text of a body and parse a typed body", () => {
      const held = none;
      expect(Request.bodyText(held)).toBe("");
      const parsed = Request.parseBody(held, '{"query": "latest"}');
      if (!("value" in parsed)) throw new Error(parsed.error);
      expect(parsed.value.fields).toMatchObject([
        { pointer: "/query", default: "latest" },
      ]);
      expect(Request.bodyText(parsed.value)).toBe('{"query":"latest"}');
    });

    it("should keep the key of a field that a new body keeps", () => {
      const held = Request.parseBody(none, '{"a": 1}');
      if (!("value" in held)) throw new Error(held.error);
      const next = Request.parseBody(held.value, '{"a": 2, "b": 3}');
      if (!("value" in next)) throw new Error(next.error);
      expect(next.value.fields[0].key).toBe(held.value.fields[0].key);
      expect(next.value.fields).toHaveLength(2);
    });

    it("should send no body for empty text", () => {
      const held = Request.parseBody(none, '{"a": 1}');
      if (!("value" in held)) throw new Error(held.error);
      const cleared = Request.parseBody(held.value, "");
      if (!("value" in cleared)) throw new Error(cleared.error);
      expect(cleared.value).toMatchObject({ format: "text", prefix: "", fields: [] });
    });

    it("should send text that is not one JSON document as text", () => {
      const parsed = Request.parseBody(none, "MEAS:VOLT? (@1)");
      if (!("value" in parsed)) throw new Error(parsed.error);
      expect(parsed.value).toMatchObject({ format: "text", prefix: "MEAS:VOLT? (@1)" });
    });

    it("should refuse text that is not a document of the format of a body", () => {
      const held = Request.parseBody(none, '{"a": 1}');
      if (!("value" in held)) throw new Error(held.error);
      expect(Request.parseBody(held.value, "not json")).toHaveProperty("error");
    });

    it("should give and keep {} for a JSON body with no fields", () => {
      const empty = icd.payloadZ.parse({ format: "json" });
      expect(Request.bodyText(empty)).toBe("{}");
      const kept = Request.parseBody(empty, "{}");
      if (!("value" in kept)) throw new Error(kept.error);
      expect(kept.value).toMatchObject({ format: "json", fields: [] });
      const typed = Request.parseBody(none, "{ }");
      if (!("value" in typed)) throw new Error(typed.error);
      expect(typed.value).toMatchObject({ format: "json", fields: [] });
    });

    it("should keep the whitespace of a text body", () => {
      const parsed = Request.parseBody(none, " MEAS:VOLT?\n");
      if (!("value" in parsed)) throw new Error(parsed.error);
      expect(parsed.value).toMatchObject({ format: "text", prefix: " MEAS:VOLT?\n" });
      const cleared = Request.parseBody(parsed.value, " \n");
      if (!("value" in cleared)) throw new Error(cleared.error);
      expect(cleared.value).toMatchObject({ format: "text", prefix: "", fields: [] });
    });

    it("should give no text for a body that a user cannot type", () => {
      const open = icd.payloadZ.parse({
        format: "json",
        fields: [icd.jsonFieldZ.parse({ name: "a", pointer: "/a", type: "float" })],
      });
      expect(Request.bodyText(open)).toBeNull();
    });
  });

  describe("toCurl", () => {
    const id = createParameter("id", "path");
    const page = createParameter("page", "query", "1");
    const accept = createParameter("Accept", "header", "text/plain");
    const key = createParameter("X-Key", "header");

    it("should give the filled request and leave out a header with no value", () => {
      const message = createMessage("GET", {
        path: "/units/{id}",
        parameters: [id, page, accept, key],
      });
      expect(Request.toCurl(message, [createValue(id.key, "3")])).toEqual({
        method: "GET",
        path: "/units/3",
        queryParams: [{ parameter: "page", value: "1" }],
        headers: [{ name: "Accept", value: "text/plain" }],
        body: "",
      });
    });

    it("should give a fixed JSON body only when asked for it", () => {
      const message = createMessage("POST", { method: "POST", path: "/a" });
      expect(Request.toCurl(message, [], true).body).toBe("{}");
      expect(Request.toCurl(message).body).toBe("");
    });

    it("should give the bytes of a text body with the type that the Driver sends", () => {
      const message = {
        ...createMessage("POST", { method: "POST", path: "/a" }),
        payload: icd.payloadZ.parse({ format: "text", prefix: "A\n" }),
      };
      expect(Request.toCurl(message, [], true)).toMatchObject({
        body: "A\n",
        contentType: "text/plain",
      });
    });

    it("should leave out a body with open fields", () => {
      const open = icd.jsonFieldZ.parse({ name: "a", pointer: "/a", type: "float" });
      const message = {
        ...createMessage("POST", { method: "POST", path: "/a" }),
        payload: icd.payloadZ.parse({ format: "json", fields: [open] }),
      };
      expect(Request.toCurl(message, [], true).body).toBe("");
    });
  });

  describe("fromCurl", () => {
    const READ = { methods: ["GET", "POST"], body: true } as const;
    const WRITE = { methods: ["POST", "PUT", "PATCH"], body: false } as const;
    const command = {
      method: "GET",
      path: "/a",
      queryParams: [],
      headers: [],
      body: "",
    } as const satisfies Parameters<typeof Request.fromCurl>[2];

    it("should refuse a method that the endpoint cannot send", () => {
      const message = createMessage("GET", {});
      expect(() =>
        Request.fromCurl(message, [], { ...command, method: "PUT" }, READ),
      ).toThrow("This endpoint sends GET or POST, and the command sends PUT.");
    });

    it("should keep the key and default of a parameter that the command names", () => {
      const accept = createParameter("Accept", "header", "text/plain");
      const old = createParameter("old", "query");
      const message = createMessage("GET", { path: "/a", parameters: [accept, old] });
      const next = Request.fromCurl(
        message,
        [],
        {
          ...command,
          queryParams: [{ parameter: "page", value: "2" }],
          headers: [{ name: "accept", value: "text/csv" }],
        },
        READ,
      );
      expect(next.http.parameters).toEqual([
        expect.objectContaining({ name: "page", location: "query" }),
        accept,
      ]);
      const channel: icd.WriteBinding = { type: "channel", field: "f", channel: 1 };
      expect(next.bind([createValue(old.key, "1"), channel])).toEqual([
        channel,
        createValue(next.http.parameters[0].key, "2"),
        createValue(accept.key, "text/csv"),
      ]);
      expect(next.moved).toBe(false);
    });

    it("should match a query parameter by case", () => {
      const page = createParameter("Page", "query");
      const message = createMessage("GET", { path: "/a", parameters: [page] });
      const next = Request.fromCurl(
        message,
        [],
        { ...command, queryParams: [{ parameter: "page", value: "2" }] },
        READ,
      );
      expect(next.http.parameters[0].key).not.toBe(page.key);
    });

    describe("a path with a parameter", () => {
      const id = createParameter("id", "path");
      const message = createMessage("GET", { path: "/units/{id}", parameters: [id] });
      const bindings = [createValue(id.key, "3")];

      it("should stay when the command sends to the same path", () => {
        const next = Request.fromCurl(
          message,
          bindings,
          { ...command, path: "/units/3" },
          READ,
        );
        expect(next.http).toMatchObject({ path: "/units/{id}", parameters: [id] });
        expect(next.bind(bindings)).toEqual(bindings);
        expect(next.moved).toBe(false);
      });

      it("should lose the parameter when the command sends to another path", () => {
        const next = Request.fromCurl(
          message,
          bindings,
          { ...command, path: "/units/4" },
          READ,
        );
        expect(next.http).toMatchObject({ path: "/units/4", parameters: [] });
        expect(next.bind(bindings)).toEqual([]);
        expect(next.moved).toBe(true);
      });
    });

    describe("body", () => {
      const post = { ...command, method: "POST" } as const;
      const message = {
        ...createMessage("POST", { method: "POST", path: "/a" }),
        payload: icd.payloadZ.parse({ format: "text" }),
      };

      it("should make a JSON payload of a JSON object, with its type as a header", () => {
        const next = Request.fromCurl(
          message,
          [],
          { ...post, body: '{"on":true}', contentType: "application/json" },
          READ,
        );
        expect(next.payload).toMatchObject({
          format: "json",
          fields: [{ pointer: "/on", default: true }],
        });
        expect(next.http.parameters).toMatchObject([
          { name: "Content-Type", location: "header" },
        ]);
        expect(next.notes).toEqual([]);
      });

      it("should make a JSON payload with no fields of an empty object", () => {
        const next = Request.fromCurl(message, [], { ...post, body: "{}" }, READ);
        expect(next.payload).toMatchObject({ format: "json", fields: [] });
      });

      it("should keep open fields with no warning when the command has no body", () => {
        const open = icd.jsonFieldZ.parse({ name: "a", pointer: "/a", type: "float" });
        const payload = icd.payloadZ.parse({ format: "json", fields: [open] });
        const next = Request.fromCurl({ ...message, payload }, [], post, READ);
        expect(next.payload).toBeUndefined();
        expect(next.notes).toEqual([]);
      });

      it("should send any other body as its bytes", () => {
        const next = Request.fromCurl(message, [], { ...post, body: "x=1\n" }, READ);
        expect(next.payload).toMatchObject({ format: "text", prefix: "x=1\n" });
      });

      it("should keep open fields and warn that the body was left out", () => {
        const open = icd.jsonFieldZ.parse({ name: "a", pointer: "/a", type: "float" });
        const next = Request.fromCurl(
          {
            ...message,
            payload: icd.payloadZ.parse({ format: "json", fields: [open] }),
          },
          [],
          { ...post, body: '{"b":1}', contentType: "application/json" },
          READ,
        );
        expect(next.payload).toBeUndefined();
        expect(next.http.parameters).toEqual([]);
        expect(next.notes).toMatchObject([
          { variant: "warning", message: "Left out body of cURL command" },
        ]);
      });

      describe("a fixed JSON body with fields", () => {
        const { payload } = Request.fromCurl(
          message,
          [],
          { ...post, body: '{"on":true}' },
          READ,
        );
        const json = { ...message, payload: payload ?? message.payload };

        it("should stay with a warning when the command sends another format", () => {
          const next = Request.fromCurl(
            json,
            [],
            {
              ...post,
              body: "x=1",
              contentType: "application/x-www-form-urlencoded",
            },
            READ,
          );
          expect(next.payload).toBeUndefined();
          expect(next.http.parameters).toEqual([]);
          expect(next.notes).toMatchObject([
            { variant: "warning", message: "Left out body of cURL command" },
          ]);
        });

        it("should keep its own Content-Type when the command sends another format", () => {
          const type = createParameter("content-type", "header");
          const bindings = [createValue(type.key, "application/vnd.api+json")];
          const http = icd.httpRequestZ.parse({ ...json.http, parameters: [type] });
          const form = {
            ...post,
            headers: [
              { name: "Content-Type", value: "application/x-www-form-urlencoded" },
              { name: "X-Unit", value: "1" },
            ],
            body: "x=1",
          };
          const next = Request.fromCurl({ ...json, http }, bindings, form, READ);
          expect(next.http.parameters).toEqual([
            expect.objectContaining({ name: "X-Unit" }),
            type,
          ]);
          expect(next.bind(bindings)).toEqual([
            bindings[0],
            createValue(next.http.parameters[0].key, "1"),
          ]);
        });

        it("should take the values of a JSON body and keep the keys of its fields", () => {
          const next = Request.fromCurl(
            json,
            [],
            { ...post, body: '{"on":false}' },
            READ,
          );
          expect(next.payload?.fields).toMatchObject([
            { key: json.payload.fields[0].key, default: false },
          ]);
          expect(next.notes).toEqual([]);
        });

        it("should be cleared by a command with no body", () => {
          const next = Request.fromCurl(json, [], post, READ);
          expect(next.payload).toMatchObject({
            format: "text",
            prefix: "",
            fields: [],
          });
          expect(next.notes).toEqual([]);
        });
      });

      it("should clear the body and warn when the command sends a GET", () => {
        const next = Request.fromCurl(message, [], { ...command, body: "x=1" }, READ);
        expect(next.payload).toMatchObject({ format: "text", prefix: "", fields: [] });
        expect(next.notes).toMatchObject([{ variant: "warning" }]);
      });

      describe("the Content-Type of a write", () => {
        const type = createParameter("Content-Type", "header", "text/csv");
        const write = {
          ...message,
          http: icd.httpRequestZ.parse({ ...message.http, parameters: [type] }),
        };

        it("should stay when the command gives none with -H", () => {
          const sent = { ...post, body: "x=1", contentType: "text/plain" };
          const next = Request.fromCurl(write, [], sent, WRITE);
          expect(next.http.parameters).toEqual([type]);
          expect(next.bind([])).toEqual([]);
        });

        it("should become the one that the command gives with -H", () => {
          const headers = [{ name: "Content-Type", value: "text/plain" }];
          const next = Request.fromCurl(write, [], { ...post, headers }, WRITE);
          expect(next.http.parameters).toEqual([type]);
          expect(next.bind([])).toEqual([createValue(type.key, "text/plain")]);
        });
      });

      it("should leave the body of a write to its message", () => {
        const next = Request.fromCurl(
          message,
          [],
          { ...post, body: '{"b":1}', contentType: "application/json" },
          WRITE,
        );
        expect(next.payload).toBeUndefined();
        expect(next.http.parameters).toEqual([]);
        expect(next.notes).toMatchObject([
          { variant: "warning", message: "Left out body of cURL command" },
        ]);
      });
    });
  });
});
