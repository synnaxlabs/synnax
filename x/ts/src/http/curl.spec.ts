// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { http } from "@/http";

describe("http.parseCurl", () => {
  it("should read a GET request from a bare URL", () => {
    expect(http.parseCurl("curl https://device.local/status")).toEqual({
      method: "GET",
      url: "https://device.local/status",
      headers: [],
      body: "",
    });
  });

  it("should give http to a URL with no scheme", () => {
    expect(http.parseCurl("curl 192.168.1.20/rpc").url).toBe("http://192.168.1.20/rpc");
  });

  it("should read the method of -X, --request, and -XPOST", () => {
    expect(http.parseCurl("curl -X PUT http://a/b").method).toBe("PUT");
    expect(http.parseCurl("curl --request patch http://a/b").method).toBe("PATCH");
    expect(http.parseCurl("curl -XPOST http://a/b").method).toBe("POST");
  });

  it("should read headers of -H and --header", () => {
    const req = http.parseCurl(
      `curl -H 'Accept: application/json' --header "X-Id:  7 " http://a`,
    );
    expect(req.headers).toEqual([
      { name: "Accept", value: "application/json" },
      { name: "X-Id", value: "7" },
    ]);
  });

  it("should keep a header with an empty value and drop one that curl removes", () => {
    const req = http.parseCurl("curl -H 'X-Empty;' -H 'Accept:' http://a");
    expect(req.headers).toEqual([{ name: "X-Empty", value: "" }]);
  });

  it("should send the body of -d as a POST", () => {
    const req = http.parseCurl(`curl http://a/rpc -d '{"id":1,"method":"Switch.Set"}'`);
    expect(req.method).toBe("POST");
    expect(req.body).toBe('{"id":1,"method":"Switch.Set"}');
  });

  it("should read --data, --data-raw, and --data-binary bodies", () => {
    expect(http.parseCurl("curl --data a=1 http://a").body).toBe("a=1");
    expect(http.parseCurl("curl --data-raw '@literal' http://a").body).toBe("@literal");
    expect(http.parseCurl("curl --data-binary x http://a").body).toBe("x");
  });

  it("should join several bodies with &", () => {
    expect(http.parseCurl("curl -d a=1 -d b=2 http://a").body).toBe("a=1&b=2");
  });

  it("should encode the content of --data-urlencode", () => {
    expect(http.parseCurl("curl --data-urlencode 'q=a b&c' http://a").body).toBe(
      "q=a%20b%26c",
    );
    expect(http.parseCurl("curl --data-urlencode '=a b' http://a").body).toBe("a%20b");
  });

  it("should move the body to the query with -G", () => {
    const req = http.parseCurl("curl -G -d id=0 -d on=true http://a/relay?x=1");
    expect(req).toMatchObject({
      method: "GET",
      url: "http://a/relay?x=1&id=0&on=true",
      body: "",
    });
  });

  it("should set JSON headers with --json", () => {
    const req = http.parseCurl(`curl --json '{"on":true}' http://a`);
    expect(req.method).toBe("POST");
    expect(req.headers).toEqual([
      { name: "Content-Type", value: "application/json" },
      { name: "Accept", value: "application/json" },
    ]);
  });

  it("should read the credentials of -u and --user", () => {
    expect(http.parseCurl("curl -u admin:secret http://a").user).toBe("admin:secret");
    expect(http.parseCurl("curl --user 'a b:c' http://a").user).toBe("a b:c");
  });

  it("should read the URL of --url", () => {
    expect(http.parseCurl("curl --url http://a/b").url).toBe("http://a/b");
  });

  it("should read flags joined to one word", () => {
    const req = http.parseCurl("curl -sSLX DELETE http://a");
    expect(req.method).toBe("DELETE");
  });

  it("should send HEAD with -I", () => {
    expect(http.parseCurl("curl -I http://a").method).toBe("HEAD");
  });

  it("should map -A, -e, and -b to headers", () => {
    const req = http.parseCurl("curl -A agent -e http://r -b 'a=1' http://a");
    expect(req.headers).toEqual([
      { name: "User-Agent", value: "agent" },
      { name: "Referer", value: "http://r" },
      { name: "Cookie", value: "a=1" },
    ]);
  });

  it("should skip options that do not change the request", () => {
    const req = http.parseCurl(
      "curl -s -k --compressed --max-time 5 -o out.json --location http://a",
    );
    expect(req).toMatchObject({ method: "GET", url: "http://a" });
  });

  it("should join lines that end in a backslash", () => {
    const req = http.parseCurl(
      `curl -X POST \\\n  -H 'Content-Type: application/json' \\\r\n  http://a/b`,
    );
    expect(req.method).toBe("POST");
    expect(req.headers).toHaveLength(1);
    expect(req.url).toBe("http://a/b");
  });

  it("should read double quotes with escapes", () => {
    const req = http.parseCurl(`curl -d "{\\"a\\": \\"\\$x\\"}" http://a`);
    expect(req.body).toBe('{"a": "$x"}');
  });

  it("should read single quotes with no escapes", () => {
    const req = http.parseCurl(`curl -d '{"a": "b\\n"}' http://a`);
    expect(req.body).toBe('{"a": "b\\n"}');
  });

  it("should read a quote that a shell closes and opens again", () => {
    expect(http.parseCurl(`curl -d 'it'\\''s' http://a`).body).toBe("it's");
  });

  it("should read ANSI-C quotes", () => {
    const req = http.parseCurl(`curl --data-raw $'a\\nb \\'c\\' \\u00e9' http://a`);
    expect(req.body).toBe("a\nb 'c' é");
  });

  it("should skip a $ prompt before the command", () => {
    expect(http.parseCurl("$ curl http://a").url).toBe("http://a");
  });

  it("should throw on a command that is not curl", () => {
    expect(() => http.parseCurl("wget http://a")).toThrow(
      "The command does not start with curl",
    );
  });

  it("should throw on a command with no URL", () => {
    expect(() => http.parseCurl("curl -X GET")).toThrow("The command has no URL");
  });

  it("should throw on a command with two URLs", () => {
    expect(() => http.parseCurl("curl http://a http://b")).toThrow(
      "The command has more than one URL",
    );
  });

  it("should throw on an option it cannot read", () => {
    expect(() => http.parseCurl("curl --proxy x http://a")).toThrow(
      "The command has the option --proxy, which is not supported",
    );
    expect(() => http.parseCurl("curl -x proxy http://a")).toThrow(
      "The command has the option -x, which is not supported",
    );
  });

  it("should throw on a body read from a file", () => {
    expect(() => http.parseCurl("curl -d @body.json http://a")).toThrow(
      "The command reads the body from the file body.json",
    );
  });

  it("should throw on a quote that does not close", () => {
    expect(() => http.parseCurl("curl -d 'a http://a")).toThrow(
      "The command has a quote that does not close",
    );
  });

  it("should throw on an option with no value", () => {
    expect(() => http.parseCurl("curl http://a -H")).toThrow(
      "The option -H has no value",
    );
  });

  it("should throw on a method that is not an HTTP method", () => {
    expect(() => http.parseCurl("curl -X FETCH http://a")).toThrow(
      "The command sends the method FETCH, which is not supported",
    );
  });
});

describe("http.formatCurl", () => {
  it("should leave out the method of a GET with no body", () => {
    expect(http.formatCurl({ url: "http://a/status" })).toBe("curl http://a/status");
  });

  it("should put each option on its own line", () => {
    expect(
      http.formatCurl({
        method: "POST",
        url: "https://a/rpc?id=0&on=true",
        headers: [{ name: "Content-Type", value: "application/json" }],
        body: `{"name":"it's"}`,
      }),
    ).toBe(
      [
        "curl -X POST 'https://a/rpc?id=0&on=true' \\",
        "  -H 'Content-Type: application/json' \\",
        `  --data-raw '{"name":"it'\\''s"}'`,
      ].join("\n"),
    );
  });

  it("should give a header with no value a semicolon", () => {
    expect(
      http.formatCurl({ url: "http://a", headers: [{ name: "X-Empty", value: "" }] }),
    ).toBe("curl http://a \\\n  -H 'X-Empty;'");
  });

  it("should give the method of a GET with a body", () => {
    expect(http.formatCurl({ url: "http://a", body: "x" })).toBe(
      "curl -X GET http://a \\\n  --data-raw x",
    );
  });

  it("should read back as the request it formats", () => {
    const req: http.CurlRequest = {
      method: "PATCH",
      url: "http://[fe80::1]:8080/a b?q=$HOME",
      headers: [
        { name: "Accept", value: "*/*" },
        { name: "X-Empty", value: "" },
      ],
      body: `line one\nline 'two' "three" \\ $x`,
      user: "admin:p@ss word",
    };
    expect(http.parseCurl(http.formatCurl(req))).toEqual(req);
  });

  it("should read back a HEAD request", () => {
    const req = http.parseCurl(http.formatCurl({ method: "HEAD", url: "http://a" }));
    expect(req.method).toBe("HEAD");
  });
});
