// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Curl } from "@/feature/http/curl";

describe("Curl.parseCommand", () => {
  it("should read a GET request from a bare URL", () => {
    expect(Curl.parseCommand("curl https://device.local/status")).toEqual({
      method: "GET",
      url: "https://device.local/status",
      headers: [],
      body: "",
    });
  });

  it("should give http to a URL with no scheme", () => {
    expect(Curl.parseCommand("curl 192.168.1.20/rpc").url).toBe(
      "http://192.168.1.20/rpc",
    );
  });

  it("should read the method of -X, --request, and -XPOST", () => {
    expect(Curl.parseCommand("curl -X PUT http://a/b").method).toBe("PUT");
    expect(Curl.parseCommand("curl --request patch http://a/b").method).toBe("PATCH");
    expect(Curl.parseCommand("curl -XPOST http://a/b").method).toBe("POST");
  });

  it("should read headers of -H and --header", () => {
    const req = Curl.parseCommand(
      `curl -H 'Accept: application/json' --header "X-Id:  7 " http://a`,
    );
    expect(req.headers).toEqual([
      { name: "Accept", value: "application/json" },
      { name: "X-Id", value: "7" },
    ]);
  });

  it("should keep a header with an empty value and drop one that curl removes", () => {
    const req = Curl.parseCommand("curl -H 'X-Empty;' -H 'Accept:' http://a");
    expect(req.headers).toEqual([{ name: "X-Empty", value: "" }]);
  });

  it("should send the body of -d as a POST", () => {
    const req = Curl.parseCommand(
      `curl http://a/rpc -d '{"id":1,"method":"Switch.Set"}'`,
    );
    expect(req.method).toBe("POST");
    expect(req.body).toBe('{"id":1,"method":"Switch.Set"}');
  });

  it("should give the body of -d the form Content-Type apart from the headers", () => {
    for (const option of ["-d", "--data-raw", "--data-urlencode"]) {
      const req = Curl.parseCommand(`curl ${option} a=1 http://a`);
      expect(req.headers).toEqual([]);
      expect(req.contentType).toBe("application/x-www-form-urlencoded");
    }
  });

  it("should keep the Content-Type that -H gives a body of -d", () => {
    const req = Curl.parseCommand(
      "curl -d '{}' -H 'content-type: application/json' http://a",
    );
    expect(req.headers).toEqual([{ name: "content-type", value: "application/json" }]);
    expect(req.contentType).toBeUndefined();
  });

  it("should give no Content-Type when -G moves the body to the query", () => {
    const req = Curl.parseCommand("curl -G -d a=1 http://a");
    expect(req.headers).toEqual([]);
    expect(req.contentType).toBeUndefined();
  });

  it("should read --data, --data-raw, and --data-binary bodies", () => {
    expect(Curl.parseCommand("curl --data a=1 http://a").body).toBe("a=1");
    expect(Curl.parseCommand("curl --data-raw '@literal' http://a").body).toBe(
      "@literal",
    );
    expect(Curl.parseCommand("curl --data-binary x http://a").body).toBe("x");
  });

  it("should join several bodies with &", () => {
    expect(Curl.parseCommand("curl -d a=1 -d b=2 http://a").body).toBe("a=1&b=2");
  });

  it("should encode the content of --data-urlencode", () => {
    expect(Curl.parseCommand("curl --data-urlencode 'q=a b&c' http://a").body).toBe(
      "q=a%20b%26c",
    );
    expect(Curl.parseCommand("curl --data-urlencode '=a b' http://a").body).toBe(
      "a%20b",
    );
  });

  it("should move the body to the query with -G", () => {
    const req = Curl.parseCommand("curl -G -d id=0 -d on=true http://a/relay?x=1");
    expect(req).toMatchObject({
      method: "GET",
      url: "http://a/relay?x=1&id=0&on=true",
      body: "",
    });
  });

  it("should set JSON headers with --json", () => {
    const req = Curl.parseCommand(`curl --json '{"on":true}' http://a`);
    expect(req.method).toBe("POST");
    expect(req.headers).toEqual([{ name: "Accept", value: "application/json" }]);
    expect(req.contentType).toBe("application/json");
  });

  it("should let a -H after --json replace or remove its headers", () => {
    const req = Curl.parseCommand(
      `curl --json '{}' -H 'Accept: application/vnd.api+json' ` +
        "-H 'Content-Type:' http://a",
    );
    expect(req.headers).toEqual([
      { name: "Accept", value: "application/vnd.api+json" },
    ]);
    expect(req.contentType).toBeUndefined();
  });

  it("should prefer the JSON Content-Type over the form one", () => {
    const req = Curl.parseCommand(`curl -d a=1 --json '{}' http://a`);
    expect(req.contentType).toBe("application/json");
    expect(req.headers).toHaveLength(1);
  });

  it("should join the data of --json to the data before it with no &", () => {
    expect(Curl.parseCommand(`curl --json '{"on":' --json 'true}' http://a`).body).toBe(
      '{"on":true}',
    );
    expect(Curl.parseCommand("curl -d a --json b http://a").body).toBe("ab");
    expect(Curl.parseCommand("curl --json a -d b http://a").body).toBe("a&b");
  });

  it("should read the credentials of -u and --user", () => {
    expect(Curl.parseCommand("curl -u admin:secret http://a").user).toBe(
      "admin:secret",
    );
    expect(Curl.parseCommand("curl --user 'a b:c' http://a").user).toBe("a b:c");
  });

  it("should read the URL of --url", () => {
    expect(Curl.parseCommand("curl --url http://a/b").url).toBe("http://a/b");
  });

  it("should read flags joined to one word", () => {
    const req = Curl.parseCommand("curl -sSLX DELETE http://a");
    expect(req.method).toBe("DELETE");
  });

  it("should send HEAD with -I", () => {
    expect(Curl.parseCommand("curl -I http://a").method).toBe("HEAD");
  });

  it("should map -A, -e, and -b to headers", () => {
    const req = Curl.parseCommand("curl -A agent -e http://r -b 'a=1' http://a");
    expect(req.headers).toEqual([
      { name: "User-Agent", value: "agent" },
      { name: "Referer", value: "http://r" },
      { name: "Cookie", value: "a=1" },
    ]);
  });

  it("should let a -H in either order win over -A, -e, and -b", () => {
    const req = Curl.parseCommand(
      "curl -H 'User-Agent: x' -A y -e http://r -H 'referer: http://s' -b a=1 " +
        "-H 'Cookie;' http://a",
    );
    expect(req.headers).toEqual([
      { name: "User-Agent", value: "x" },
      { name: "referer", value: "http://s" },
      { name: "Cookie", value: "" },
    ]);
  });

  it("should join the cookies of several -b options", () => {
    expect(Curl.parseCommand("curl -b a=1 -b b=2 http://a").headers).toEqual([
      { name: "Cookie", value: "a=1; b=2" },
    ]);
  });

  it("should skip options that do not change the request", () => {
    const req = Curl.parseCommand(
      "curl -s -k --compressed --max-time 5 -o out.json --location http://a",
    );
    expect(req).toMatchObject({ method: "GET", url: "http://a" });
  });

  it("should join lines that end in a backslash", () => {
    const req = Curl.parseCommand(
      `curl -X POST \\\n  -H 'Content-Type: application/json' \\\r\n  http://a/b`,
    );
    expect(req.method).toBe("POST");
    expect(req.headers).toHaveLength(1);
    expect(req.url).toBe("http://a/b");
  });

  it("should join lines that end in a cmd caret or a PowerShell backtick", () => {
    for (const end of ["^", "`"]) {
      const req = Curl.parseCommand(
        `curl.exe -X POST ${end}\n  -H "Accept: */*" ${end}\r\n  http://a/b`,
      );
      expect(req).toMatchObject({ method: "POST", url: "http://a/b" });
      expect(req.headers).toEqual([{ name: "Accept", value: "*/*" }]);
    }
  });

  it("should keep a caret or a backtick inside a line", () => {
    expect(Curl.parseCommand("curl -d 'a^b' -d c`d http://a").body).toBe("a^b&c`d");
  });

  it("should read double quotes with escapes", () => {
    const req = Curl.parseCommand(`curl -d "{\\"a\\": \\"\\$x\\"}" http://a`);
    expect(req.body).toBe('{"a": "$x"}');
  });

  it("should read single quotes with no escapes", () => {
    const req = Curl.parseCommand(`curl -d '{"a": "b\\n"}' http://a`);
    expect(req.body).toBe('{"a": "b\\n"}');
  });

  it("should read a quote that a shell closes and opens again", () => {
    expect(Curl.parseCommand(`curl -d 'it'\\''s' http://a`).body).toBe("it's");
  });

  it("should read ANSI-C quotes", () => {
    const req = Curl.parseCommand(`curl --data-raw $'a\\nb \\'c\\' \\u00e9' http://a`);
    expect(req.body).toBe("a\nb 'c' é");
  });

  it("should skip a $ prompt before the command", () => {
    expect(Curl.parseCommand("$ curl http://a").url).toBe("http://a");
  });

  it("should send POST for an empty body", () => {
    expect(Curl.parseCommand("curl -d '' http://a/rpc/Shelly.Reboot")).toMatchObject({
      method: "POST",
      body: "",
    });
    expect(Curl.parseCommand("curl -G -d '' http://a").method).toBe("GET");
  });

  it("should stop at an unquoted shell operator", () => {
    for (const command of [
      "curl http://a/status | jq .",
      "curl http://a/status && echo done",
      "curl http://a/status; echo done",
      "curl http://a/status > out.json",
      "curl http://a/status 2>/dev/null",
      "curl http://a/status&",
    ])
      expect(Curl.parseCommand(command).url).toBe("http://a/status");
  });

  it("should return the text from the operator on", () => {
    expect(Curl.parseCommand("curl http://a/status | jq .").rest).toBe("| jq .");
    expect(Curl.parseCommand("curl http://a/status 2>/dev/null").rest).toBe(
      "2>/dev/null",
    );
    expect(Curl.parseCommand("curl http://a/status").rest).toBeUndefined();
  });

  it("should keep an & inside an unquoted URL", () => {
    const req = Curl.parseCommand("curl http://dev/rpc/Switch.Set?id=0&on=true");
    expect(req.url).toBe("http://dev/rpc/Switch.Set?id=0&on=true");
    expect(req.rest).toBeUndefined();
  });

  it("should end the command at && after a word", () => {
    expect(Curl.parseCommand("curl http://a/b&&echo done")).toMatchObject({
      url: "http://a/b",
      rest: "&&echo done",
    });
  });

  it("should keep a quoted shell operator", () => {
    expect(Curl.parseCommand(`curl -d 'a|b;c>d&e' http://a`).body).toBe("a|b;c>d&e");
  });

  it("should read curl.exe and a path to curl", () => {
    expect(Curl.parseCommand("curl.exe http://a").url).toBe("http://a");
    expect(Curl.parseCommand("/usr/bin/curl http://a").url).toBe("http://a");
  });

  it("should throw on a command that is not curl", () => {
    expect(() => Curl.parseCommand("wget http://a")).toThrow(
      "The command does not start with curl.",
    );
  });

  it("should throw on a command with no URL", () => {
    expect(() => Curl.parseCommand("curl -X GET")).toThrow("The command has no URL.");
  });

  it("should throw on a command with two URLs", () => {
    expect(() => Curl.parseCommand("curl http://a http://b")).toThrow(
      "The command has more than one URL.",
    );
  });

  it("should throw on an option it cannot read", () => {
    expect(() => Curl.parseCommand("curl --proxy x http://a")).toThrow(
      "The command has the option `--proxy`, which is not supported.",
    );
    expect(() => Curl.parseCommand("curl -x proxy http://a")).toThrow(
      "The command has the option `-x`, which is not supported.",
    );
  });

  it("should throw on a body read from a file", () => {
    expect(() => Curl.parseCommand("curl -d @body.json http://a")).toThrow(
      "The command reads the body from the file `body.json`.",
    );
  });

  it("should throw on headers read from a file", () => {
    expect(() => Curl.parseCommand("curl -H @headers.txt http://a")).toThrow(
      "The command reads headers from the file `headers.txt`.",
    );
  });

  it("should throw on a quote that does not close", () => {
    expect(() => Curl.parseCommand("curl -d 'a http://a")).toThrow(
      "The command has a quote that does not close.",
    );
  });

  it("should throw on an option with no value", () => {
    expect(() => Curl.parseCommand("curl http://a -H")).toThrow(
      "The option `-H` has no value.",
    );
  });

  it("should throw on a method that is not an HTTP method", () => {
    expect(() => Curl.parseCommand("curl -X FETCH http://a")).toThrow(
      "The command sends the method FETCH, which is not supported.",
    );
  });
});

describe("Curl.formatCommand", () => {
  it("should leave out the method of a GET with no body", () => {
    expect(Curl.formatCommand({ url: "http://a/status" })).toBe("curl http://a/status");
  });

  it("should put each option on its own line", () => {
    expect(
      Curl.formatCommand({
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
      Curl.formatCommand({
        url: "http://a",
        headers: [{ name: "X-Empty", value: "" }],
      }),
    ).toBe("curl http://a \\\n  -H 'X-Empty;'");
  });

  it("should give a header with a blank value a semicolon", () => {
    const command = Curl.formatCommand({
      url: "http://a",
      headers: [{ name: "X-Blank", value: "  " }],
    });
    expect(command).toBe("curl http://a \\\n  -H 'X-Blank;'");
    expect(Curl.parseCommand(command).headers).toEqual([
      { name: "X-Blank", value: "" },
    ]);
  });

  it("should give the method of a GET with a body", () => {
    expect(Curl.formatCommand({ url: "http://a", body: "x" })).toBe(
      "curl -X GET http://a \\\n  -H Content-Type: \\\n  --data-raw x",
    );
  });

  it("should remove the form Content-Type from a body with no Content-Type", () => {
    expect(Curl.formatCommand({ method: "POST", url: "http://a", body: "x" })).toBe(
      "curl -X POST http://a \\\n  -H Content-Type: \\\n  --data-raw x",
    );
    expect(
      Curl.formatCommand({
        method: "POST",
        url: "http://a",
        headers: [{ name: "content-type", value: "text/plain" }],
        body: "x",
      }),
    ).toBe(
      "curl -X POST http://a \\\n  -H 'content-type: text/plain' \\\n  --data-raw x",
    );
  });

  it("should send contentType when the headers hold no Content-Type", () => {
    const req = Curl.parseCommand("curl -d a=1 http://a");
    expect(Curl.parseCommand(Curl.formatCommand(req)).headers).toEqual([
      { name: "Content-Type", value: "application/x-www-form-urlencoded" },
    ]);
    expect(
      Curl.formatCommand({
        method: "POST",
        url: "http://a",
        headers: [{ name: "content-type", value: "text/plain" }],
        contentType: "application/json",
        body: "x",
      }),
    ).not.toContain("application/json");
  });

  it("should read back as the request it formats", () => {
    const req: Curl.Command = {
      method: "PATCH",
      url: "http://[fe80::1]:8080/a b?q=$HOME",
      headers: [
        { name: "Accept", value: "*/*" },
        { name: "X-Empty", value: "" },
      ],
      body: `line one\nline 'two' "three" \\ $x`,
      user: "admin:p@ss word",
    };
    expect(Curl.parseCommand(Curl.formatCommand(req))).toEqual(req);
  });

  it("should read back a HEAD request", () => {
    const req = Curl.parseCommand(
      Curl.formatCommand({ method: "HEAD", url: "http://a" }),
    );
    expect(req.method).toBe("HEAD");
  });
});

describe("Curl.isProgram", () => {
  it.each(["curl", "curl.exe", "/usr/bin/curl", "C:/tools/curl.exe", "CURL.EXE"])(
    "should accept %s",
    (word) => expect(Curl.isProgram(word)).toBe(true),
  );

  it.each(["", "wget", "curly", "/curl/bin", "my-curl"])("should reject %s", (word) =>
    expect(Curl.isProgram(word)).toBe(false),
  );
});
