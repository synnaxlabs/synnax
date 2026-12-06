// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { link } from "@/link";

describe("is", () => {
  it("should return true for a simple HTTP URL", () => {
    expect(link.is("http://example.com")).toBe(true);
  });

  it("should return true for an HTTP URL with a port", () => {
    expect(link.is("http://example.com:8080")).toBe(true);
  });

  it("should return true for an HTTPS URL with path, query, and fragment", () => {
    expect(link.is("https://example.com/path?query=param#fragment")).toBe(true);
  });

  it("should return true for an IRI with IPv4", () => {
    expect(link.is("http://192.168.1.1")).toBe(true);
  });

  it("should return true for an IRI with percent-encoded spaces", () => {
    expect(link.is("http://example.com/path%20with%20spaces")).toBe(true);
  });

  it("should return true for an IRI with query and fragment", () => {
    expect(link.is("http://example.com/path?query=123#section")).toBe(true);
  });

  it("should return false for a URL with invalid characters", () => {
    expect(link.is("http://example.com/invalid|character")).toBe(false);
  });

  it("should return false for a scheme with spaces", () => {
    expect(link.is("ht tp://example.com")).toBe(false);
  });

  it("should return false for a URL with a missing host", () => {
    expect(link.is("http://")).toBe(false);
  });

  it("should return false for a URL with an unsupported scheme", () => {
    expect(link.is("xyz://example.com")).toBe(false);
  });

  it("should return false for an IPv6 with double colons", () => {
    expect(link.is("http://[2001:db8:::1]")).toBe(false);
  });

  it("should return false for a scheme with a trailing colon", () => {
    expect(link.is("http:/example.com")).toBe(false);
  });

  it("should return false for a fragment with spaces", () => {
    expect(link.is("http://example.com#invalid fragment")).toBe(false);
  });
});

describe("find", () => {
  // Returns each link as its text and its target.
  const links = (text: string): [string, string][] =>
    link.find(text).map(({ start, end, target }) => [text.slice(start, end), target]);

  it("should find no links in a text that holds none", () => {
    expect(link.find("valve opened at 14 psi")).toEqual([]);
  });

  it("should give the place of a link in the text", () => {
    expect(link.find("see https://example.com now")).toEqual([
      { start: 4, end: 23, kind: "url", target: "https://example.com" },
    ]);
  });

  it("should find each kind of link in one text", () => {
    const raw = "10.0.0.1 wrote /var/log/run.log, see https://example.com/run";
    expect(link.find(raw).map(({ kind, target }) => [kind, target])).toEqual([
      ["url", "http://10.0.0.1"],
      ["path", "/var/log/run.log"],
      ["url", "https://example.com/run"],
    ]);
  });

  it.each([
    ["a URL", "https://a.example.com", "https://a.example.com"],
    ["a www address", "www.a.example.com", "https://www.a.example.com"],
    ["an IP address with a path", "10.0.0.1/login", "http://10.0.0.1/login"],
    ["a path", "/var/log/run.log", "/var/log/run.log"],
  ])("should end %s at a bracket that it does not open", (_, text, target) => {
    expect(links(`[${text}](https://b.example.com)`)).toEqual([
      [text, target],
      ["https://b.example.com", "https://b.example.com"],
    ]);
  });

  describe("URLs", () => {
    it.each([
      ["an HTTP URL", "http://example.com"],
      ["an HTTPS URL with a path", "https://example.com/a/b?c=1&d=2#e"],
      ["a URL with a port", "http://localhost:9090/health"],
      ["a Synnax link", "synnax://cluster/7e3f/range/a1b2"],
    ])("should link %s", (_, url) => {
      expect(links(`open ${url} now`)).toEqual([[url, url]]);
    });

    it("should open a www address over HTTPS", () => {
      expect(links("go to www.example.com/docs")).toEqual([
        ["www.example.com/docs", "https://www.example.com/docs"],
      ]);
    });

    it.each([
      ["a period", "See https://example.com/a."],
      ["a comma", "https://example.com/a, then stop"],
      ["a question mark", "Is it https://example.com/a?"],
      ["an exclamation mark", "Open https://example.com/a!"],
      ["a colon", "At https://example.com/a: no data"],
      ["parentheses", "(see https://example.com/a)"],
      ["brackets", "[https://example.com/a]"],
      ["braces", "{https://example.com/a}"],
      ["double quotes", '"https://example.com/a"'],
      ["single quotes", "'https://example.com/a'"],
      ["angle brackets", "<https://example.com/a>"],
    ])("should leave %s around a URL out of the link", (_, raw) => {
      expect(links(raw)).toEqual([["https://example.com/a", "https://example.com/a"]]);
    });

    it("should keep parentheses that close inside a URL", () => {
      const url = "https://en.wikipedia.org/wiki/Rocket_(disambiguation)";
      expect(links(`(see ${url}).`)).toEqual([[url, url]]);
    });

    it("should keep brackets that close inside a URL", () => {
      const url = "http://[::1]:9090/api?ids[]=1";
      expect(links(`[see ${url}].`)).toEqual([[url, url]]);
    });

    it.each([
      ["a URL of another scheme", "ftp://example.com/file"],
      ["a domain with no scheme", "example.com"],
    ])("should not link %s", (_, text) => {
      expect(link.find(`get ${text} now`)).toEqual([]);
    });
  });

  describe("IP addresses", () => {
    it.each([
      ["an address", "10.0.0.1"],
      ["an address with a port", "10.0.0.1:9090"],
      ["an address with a path", "192.168.1.20/metrics"],
      ["an address with a port and a path", "10.0.0.1:9090/api/v1/health"],
    ])("should open %s over HTTP", (_, address) => {
      expect(links(`rack at ${address} is up`)).toEqual([
        [address, `http://${address}`],
      ]);
    });

    it("should link an address that starts the text", () => {
      expect(link.find("10.0.0.1 is up")).toMatchObject([{ start: 0, end: 8 }]);
    });

    it("should leave the period of a sentence out of the link", () => {
      expect(links("Lost 10.0.0.1.")).toEqual([["10.0.0.1", "http://10.0.0.1"]]);
    });

    it.each([
      ["a version", "v1.2.3.4"],
      ["a number with five parts", "1.2.3.4.5"],
      ["a number with three parts", "1.2.3"],
      ["a part above 255", "10.0.0.256"],
      ["a subnet", "10.0.0.0/24"],
      ["an address of another scheme", "tcp://10.0.0.1:502"],
    ])("should not link %s", (_, text) => {
      expect(link.find(`found ${text} here`)).toEqual([]);
    });
  });

  describe("file paths", () => {
    it.each([
      ["a POSIX path", "/var/log/synnax/run-1.log"],
      ["a path in the home directory", "~/logs/run-1.log"],
      ["a Windows path", "C:\\Users\\synnax\\run-1.log"],
      ["a Windows path with forward slashes", "C:/Users/synnax/run-1.log"],
    ])("should link %s", (_, path) => {
      expect(link.find(`wrote ${path} to disk`)).toEqual([
        { start: 6, end: 6 + path.length, kind: "path", target: path },
      ]);
    });

    it("should link a path that starts the text", () => {
      expect(link.find("/var/log/run.log is full")).toMatchObject([
        { start: 0, end: 16, kind: "path" },
      ]);
    });

    it.each([
      ["an equals sign", "log_path=/var/log/run.log"],
      ["an opening parenthesis", "(/var/log/run.log)"],
      ["an opening bracket", "[/var/log/run.log]"],
      ["a quote", 'cannot read "/var/log/run.log"'],
    ])("should link a path after %s", (_, raw) => {
      expect(links(raw)).toEqual([["/var/log/run.log", "/var/log/run.log"]]);
    });

    it("should leave the period of a sentence out of the link", () => {
      expect(links("See /var/log/run.log.")).toEqual([
        ["/var/log/run.log", "/var/log/run.log"],
      ]);
    });

    it.each([
      ["a line", "/app/main.go:42", "/app/main.go"],
      ["a line and a column", "/app/index.js:10:5", "/app/index.js"],
      ["a line after a Windows path", "C:\\src\\main.py:42", "C:\\src\\main.py"],
    ])("should leave %s out of the target of a path", (_, path, target) => {
      expect(links(`at ${path} here`)).toEqual([[path, target]]);
    });

    it("should end a path at a space", () => {
      expect(links("open /var/log/my run.log")).toEqual([
        ["/var/log/my", "/var/log/my"],
      ]);
    });

    it.each([
      ["a slash between words", "and/or"],
      ["a fraction", "1/2"],
      ["a unit", "50 m/s"],
      ["a lone slash", "a / b"],
      ["a relative path", "logs/run.log"],
    ])("should not link %s", (_, text) => {
      expect(link.find(`with ${text} here`)).toEqual([]);
    });

    // To open a UNC path sends the login of the user to its host.
    it.each([
      ["with backslashes", "\\\\server\\share\\run.log"],
      ["with forward slashes", "//server/share/run.log"],
    ])("should not link a UNC path %s", (_, path) => {
      expect(link.find(`open ${path} now`)).toEqual([]);
    });
  });
});
