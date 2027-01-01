// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Curl } from "@/feature/http/curl";

const createServer = (overrides: Partial<http.server.New> = {}): http.server.Server =>
  http.server.serverZ.parse({
    rack: 1,
    name: "Shelly",
    address: { host: "192.168.1.20" },
    transport: { type: "plaintext" },
    ...overrides,
  });

const SECRET = "0b8f6a3e-5d0c-4f1e-9a2b-3c4d5e6f7a8b";

describe("Curl.is", () => {
  it("should find a cURL command", () => {
    expect(Curl.is("curl http://a")).toBe(true);
    expect(Curl.is("  $ curl -X POST http://a")).toBe(true);
  });

  it("should find curl.exe and a path to curl", () => {
    expect(Curl.is("curl.exe -X POST http://a")).toBe(true);
    expect(Curl.is("/usr/bin/curl http://a")).toBe(true);
  });

  it("should not find a path", () => {
    expect(Curl.is("/rpc/Switch.GetStatus")).toBe(false);
    expect(Curl.is("curling http://a")).toBe(false);
    expect(Curl.is("/curl")).toBe(false);
  });
});

describe("Curl.parse", () => {
  it("should split the URL into a path and query parameters", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl 'http://192.168.1.20/rpc/Switch.GetStatus?id=0&x=a%20b'",
    );
    expect(request).toEqual({
      method: "GET",
      path: "/rpc/Switch.GetStatus",
      queryParams: [
        { parameter: "id", value: "0" },
        { parameter: "x", value: "a b" },
      ],
      headers: [],
      body: "",
    });
    expect(notes).toEqual([]);
  });

  it("should read the method, headers, and body", () => {
    const { request } = Curl.parse(
      createServer(),
      `curl -X POST http://192.168.1.20/rpc \\
        -H 'Content-Type: application/json' \\
        --data-raw '{"id":1,"method":"Switch.Set"}'`,
    );
    expect(request).toMatchObject({
      method: "POST",
      path: "/rpc",
      headers: [{ name: "Content-Type", value: "application/json" }],
      body: '{"id":1,"method":"Switch.Set"}',
    });
  });

  it("should keep the Content-Type that curl gives the body apart", () => {
    const { request } = Curl.parse(createServer(), "curl -d x=1 http://192.168.1.20/a");
    expect(request).toMatchObject({
      headers: [],
      body: "x=1",
      contentType: "application/x-www-form-urlencoded",
    });
  });

  it("should take the path under the base path of the server", () => {
    const server = createServer({
      address: { host: "plc.local", port: 8443 },
      transport: { type: "tls" },
      basePath: "/api/v1/",
    });
    expect(
      Curl.parse(server, "curl https://plc.local:8443/api/v1/data").request.path,
    ).toBe("/data");
    expect(Curl.parse(server, "curl https://PLC.local:8443/api/v1").request.path).toBe(
      "",
    );
  });

  it("should match a default port to a server with no port", () => {
    const server = createServer({ transport: { type: "tls" } });
    const { notes } = Curl.parse(server, "curl https://192.168.1.20:443/a");
    expect(notes).toEqual([]);
  });

  it("should note a command that sends to another server", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl https://other.local/a/b",
    );
    expect(request.path).toBe("/a/b");
    expect(notes).toEqual([
      expect.objectContaining({ message: "cURL command sends to another server" }),
    ]);
    expect(notes[0].description).toContain("https://other.local/a/b");
    expect(notes[0].description).toContain("http://192.168.1.20");
  });

  it("should note a path outside the base path of the server", () => {
    const server = createServer({ basePath: "/api" });
    const { notes } = Curl.parse(server, "curl http://192.168.1.20/other");
    expect(notes.map(({ message }) => message)).toEqual([
      "cURL command sends to another server",
    ]);
  });

  it.each([
    ["host", "curl http://192.168.1.21/a"],
    ["port", "curl http://192.168.1.20:8080/a"],
  ])("should note a command that sends to another %s", (_, command) => {
    const { request, notes } = Curl.parse(createServer(), command);
    expect(request.path).toBe("/a");
    expect(notes).toEqual([
      expect.objectContaining({ message: "cURL command sends to another server" }),
    ]);
  });

  it("should give no path for the root of another server", () => {
    const server = createServer({ transport: { type: "tls" } });
    const { request, notes } = Curl.parse(server, "curl https://other.local");
    expect(request.path).toBe("");
    expect(notes[0].description).toContain("Shelly is at https://192.168.1.20");
  });

  it("should throw on a URL that is not valid", () => {
    expect(() => Curl.parse(createServer(), "curl 'http://a b/c'")).toThrow(
      "The command sends to `http://a b/c`, which is not a valid URL.",
    );
  });

  it("should leave out the credentials of -u", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -u admin:secret http://192.168.1.20/a",
    );
    expect(JSON.stringify(request)).not.toContain("secret");
    expect(notes).toEqual([
      {
        variant: "info",
        message: "Left out credentials of cURL command",
        description:
          "An endpoint does not store credentials. The import left out `-u`. Set credentials in the authentication of Shelly.",
      },
    ]);
  });

  it("should leave out an Authorization header in any case", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -H 'authorization: Bearer abc' -H 'Accept: */*' http://192.168.1.20/a",
    );
    expect(request.headers).toEqual([{ name: "Accept", value: "*/*" }]);
    expect(notes).toHaveLength(1);
  });

  it("should leave out the API key header and parameter of the server", () => {
    const header = createServer({
      auth: { type: "api_key_header", header: "X-Api-Key", key: SECRET },
    });
    expect(
      Curl.parse(header, "curl -H 'x-api-key: k' http://192.168.1.20/a").request
        .headers,
    ).toEqual([]);
    const param = createServer({
      auth: { type: "api_key_query_param", parameter: "key", key: SECRET },
    });
    const { request, notes } = Curl.parse(
      param,
      "curl 'http://192.168.1.20/a?key=k&id=1'",
    );
    expect(request.queryParams).toEqual([{ parameter: "id", value: "1" }]);
    expect(notes).toHaveLength(1);
  });

  it("should leave out the credentials of the URL", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl http://admin:secret@192.168.1.20/a",
    );
    expect(request.path).toBe("/a");
    expect(notes.map(({ message }) => message)).toEqual([
      "Left out credentials of cURL command",
    ]);
  });

  it("should leave out the password of a URL with no user", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl http://:secret@192.168.1.20/a",
    );
    expect(request.path).toBe("/a");
    expect(notes).toHaveLength(1);
  });

  it.each([
    ["Authorization", "-H 'Authorization: Basic hidden' http://192.168.1.20/a"],
    [
      "Proxy-Authorization",
      "-H 'Proxy-Authorization: Basic hidden' http://192.168.1.20/a",
    ],
    ["X-API-Key", "-H 'X-API-Key: hidden' http://192.168.1.20/a"],
    ["api-key", "-H 'api-key: hidden' http://192.168.1.20/a"],
    ["ApiKey", "-H 'ApiKey: hidden' http://192.168.1.20/a"],
    ["X-Auth-Token", "-H 'X-Auth-Token: hidden' http://192.168.1.20/a"],
    ["X-Access-Token", "-H 'X-Access-Token: hidden' http://192.168.1.20/a"],
    ["cookie", "-H 'cookie: session=hidden' http://192.168.1.20/a"],
    ["Cookie", "-b session=hidden http://192.168.1.20/a"],
    ["API_KEY", "'http://192.168.1.20/a?API_KEY=hidden'"],
    ["apikey", "'http://192.168.1.20/a?apikey=hidden'"],
    ["access_token", "-G -d access_token=hidden http://192.168.1.20/a"],
  ])("should leave out the credential %s on a server with no auth", (name, args) => {
    const { request, notes } = Curl.parse(createServer(), `curl ${args}`);
    expect(request).toMatchObject({ path: "/a", headers: [], queryParams: [] });
    expect(notes).toEqual([
      {
        variant: "info",
        message: "Left out credentials of cURL command",
        description: `An endpoint does not store credentials. The import left out \`${name}\`. Set credentials in the authentication of Shelly.`,
      },
    ]);
  });

  it("should leave out a credential that is not the auth of the server", () => {
    const server = createServer({ auth: { type: "bearer", token: SECRET } });
    const { request, notes } = Curl.parse(
      server,
      "curl -H 'X-API-Key: k' http://192.168.1.20/a",
    );
    expect(request.headers).toEqual([]);
    expect(notes).toHaveLength(1);
  });

  it("should name each credential once in one note", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -u admin:hidden -H 'X-API-Key: hidden' -b a=hidden 'http://admin:hidden@192.168.1.20/a?api_key=hidden&api_key=hidden&id=1'",
    );
    expect(request.queryParams).toEqual([{ parameter: "id", value: "1" }]);
    expect(notes).toHaveLength(1);
    expect(notes[0].description).toContain(
      "left out `-u`, `user:password@`, `X-API-Key`, `Cookie`, `api_key`.",
    );
    expect(JSON.stringify({ request, notes })).not.toContain("hidden");
  });

  it("should keep a parameter and a header whose name can be of any value", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -H 'Token: a' -H 'X-Key: b' 'http://192.168.1.20/a?token=1&key=2'",
    );
    expect(request.headers).toEqual([
      { name: "Token", value: "a" },
      { name: "X-Key", value: "b" },
    ]);
    expect(request.queryParams).toEqual([
      { parameter: "token", value: "1" },
      { parameter: "key", value: "2" },
    ]);
    expect(notes).toEqual([]);
  });

  it("should encode the path as the Driver does", () => {
    const server = createServer({ basePath: "/live feed" });
    const { request, notes } = Curl.parse(
      server,
      "curl 'http://192.168.1.20/live%20feed/data [1]'",
    );
    expect(request.path).toBe("/data%20%5B1%5D");
    expect(notes).toEqual([]);
  });

  it("should keep the last value of a repeated header or query parameter", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -H 'Accept: a' -H 'accept: b' 'http://192.168.1.20/a?id=1&x=2&id=3'",
    );
    expect(request.headers).toEqual([{ name: "accept", value: "b" }]);
    expect(request.queryParams).toEqual([
      { parameter: "x", value: "2" },
      { parameter: "id", value: "3" },
    ]);
    expect(notes).toEqual([
      {
        variant: "warning",
        message: "Left out repeated values of cURL command",
        description:
          "An endpoint sends one value for each header and query parameter. The import kept the last value of `id`, `accept`.",
      },
    ]);
  });

  it("should leave out a header with no value", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl -H 'X-Empty;' http://192.168.1.20/a",
    );
    expect(request.headers).toEqual([]);
    expect(notes).toEqual([
      {
        variant: "warning",
        message: "Left out empty headers of cURL command",
        description:
          "An endpoint sends no header without a value. The import left out `X-Empty`.",
      },
    ]);
  });

  it("should read every query parameter of an unquoted URL", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl http://192.168.1.20/rpc/Switch.Set?id=0&on=true",
    );
    expect(request.queryParams).toEqual([
      { parameter: "id", value: "0" },
      { parameter: "on", value: "true" },
    ]);
    expect(notes).toEqual([]);
  });

  it("should warn of the text after a shell operator", () => {
    const { request, notes } = Curl.parse(
      createServer(),
      "curl http://192.168.1.20/status | jq .",
    );
    expect(request.path).toBe("/status");
    expect(notes).toEqual([
      {
        variant: "warning",
        message: "Left out end of cURL command",
        description:
          "The shell runs `| jq .` apart from curl, so the endpoint does not send it.",
      },
    ]);
  });

  it("should throw on a command it cannot read", () => {
    expect(() => Curl.parse(createServer(), "curl -d @body.json http://a")).toThrow(
      "The command reads the body from the file `body.json`.",
    );
  });
});

describe("Curl.format", () => {
  const request: Curl.Request = {
    method: "POST",
    path: "/rpc",
    queryParams: [{ parameter: "id", value: "a b" }],
    headers: [{ name: "Accept", value: "application/json" }],
    body: '{"on":true}',
  };

  it("should send the request to the base URL of the server", () => {
    const server = createServer({
      address: { host: "fe80::1", port: 8080 },
      basePath: "api/",
    });
    expect(Curl.format(server, request)).toBe(
      [
        "curl -X POST 'http://[fe80::1]:8080/api/rpc?id=a%20b' \\",
        "  -H 'Accept: application/json' \\",
        "  -H 'Content-Type: application/json' \\",
        `  --data-raw '{"on":true}'`,
      ].join("\n"),
    );
  });

  it("should encode the base path and path as the Driver does", () => {
    const server = createServer({ basePath: "/live feed" });
    const command = Curl.format(server, {
      method: "GET",
      path: "/café/a%20b?raw=1#top",
      queryParams: [{ parameter: "id", value: "0" }],
      headers: [],
      body: "",
    });
    expect(command).toBe(
      "curl 'http://192.168.1.20/live%20feed/caf%C3%A9/a%20b?raw=1&id=0'",
    );
  });

  it("should keep the Content-Type header of the endpoint", () => {
    const command = Curl.format(createServer(), {
      ...request,
      headers: [{ name: "content-type", value: "text/plain" }],
    });
    expect(command).toContain("-H 'content-type: text/plain'");
    expect(command).not.toContain("application/json");
  });

  it("should send the contentType of a request with no Content-Type header", () => {
    const command = Curl.format(createServer(), {
      ...request,
      contentType: "text/csv",
    });
    expect(command).toContain("-H 'Content-Type: text/csv'");
    expect(command).not.toContain("Content-Type: application/json");
  });

  it.each([
    ["status", "curl http://192.168.1.20/status"],
    ["?id=0", "curl 'http://192.168.1.20?id=0'"],
    ["/status?id=0#top", "curl 'http://192.168.1.20/status?id=0'"],
  ])("should join the path %s to the base URL", (path, command) => {
    const req: Curl.Request = {
      method: "GET",
      path,
      queryParams: [],
      headers: [],
      body: "",
    };
    expect(Curl.format(createServer(), req)).toBe(command);
  });

  it("should send a GET to the base URL with no path", () => {
    expect(
      Curl.format(createServer(), {
        method: "GET",
        path: "",
        queryParams: [],
        headers: [],
        body: "",
      }),
    ).toBe("curl http://192.168.1.20");
  });

  it("should put a placeholder for each secret of the server", () => {
    const bearer = Curl.format(
      createServer({ auth: { type: "bearer", token: SECRET } }),
      request,
    );
    expect(bearer).toContain("-H 'Authorization: Bearer <TOKEN>'");
    const basic = Curl.format(
      createServer({ auth: { type: "basic", username: "admin", password: SECRET } }),
      request,
    );
    expect(basic).toContain("-u 'admin:<PASSWORD>'");
    const header = Curl.format(
      createServer({ auth: { type: "api_key_header", header: "X-Key", key: SECRET } }),
      request,
    );
    expect(header).toContain("-H 'X-Key: <API_KEY>'");
    const param = Curl.format(
      createServer({
        auth: { type: "api_key_query_param", parameter: "key", key: SECRET },
      }),
      request,
    );
    expect(param).toContain("?id=a%20b&key=<API_KEY>'");
    for (const command of [bearer, basic, header, param])
      expect(command).not.toContain(SECRET);
  });

  it("should put a placeholder for each credential of the endpoint", () => {
    const command = Curl.format(createServer(), {
      method: "GET",
      path: "/a?raw=1&access_token=hidden",
      queryParams: [
        { parameter: "api_key", value: "hidden" },
        { parameter: "token", value: "1" },
      ],
      headers: [
        { name: "authorization", value: "Basic hidden" },
        { name: "X-API-Key", value: "hidden" },
        { name: "Cookie", value: "session=hidden" },
        { name: "X-Key", value: "b" },
      ],
      body: "",
    });
    expect(command).toBe(
      [
        "curl 'http://192.168.1.20/a?raw=1&access_token=<TOKEN>&api_key=<API_KEY>&token=1' \\",
        "  -H 'authorization: Basic <TOKEN>' \\",
        "  -H 'X-API-Key: <API_KEY>' \\",
        "  -H 'Cookie: <TOKEN>' \\",
        "  -H 'X-Key: b'",
      ].join("\n"),
    );
  });

  it("should send the auth of the server in place of that of the endpoint", () => {
    const get: Curl.Request = {
      ...request,
      method: "GET",
      queryParams: [],
      body: "",
    };
    const header = createServer({
      auth: { type: "api_key_header", header: "X-Key", key: SECRET },
    });
    expect(
      Curl.format(header, { ...get, headers: [{ name: "x-key", value: "hidden" }] }),
    ).toBe("curl http://192.168.1.20/rpc \\\n  -H 'X-Key: <API_KEY>'");
    const param = createServer({
      auth: { type: "api_key_query_param", parameter: "key", key: SECRET },
    });
    expect(
      Curl.format(param, {
        ...get,
        headers: [],
        queryParams: [{ parameter: "key", value: "hidden" }],
      }),
    ).toBe("curl 'http://192.168.1.20/rpc?key=<API_KEY>'");
  });

  it("should read back as the request it formats", () => {
    const server = createServer({ basePath: "/api" });
    expect(Curl.parse(server, Curl.format(server, request))).toEqual({
      request: {
        ...request,
        headers: [
          ...request.headers,
          { name: "Content-Type", value: "application/json" },
        ],
      },
      notes: [],
    });
  });
});
