// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, test } from "vitest";

import { url } from "@/url";

describe("URL", () => {
  test("URL - child", () => {
    const endpoint = new url.URL({
      host: "localhost",
      port: 8080,
      protocol: "http",
      pathPrefix: "api",
    });
    expect(endpoint.child("test").toString()).toEqual("http://localhost:8080/api/test");
  });

  test("URL - child with trailing slash", () => {
    const endpoint = new url.URL({
      host: "localhost",
      port: 8080,
      protocol: "http",
      pathPrefix: "api",
    });
    const child = endpoint.child("test/");
    expect(child.toString()).toEqual("http://localhost:8080/api/test");
  });

  test("URL - replacing protocol", () => {
    const endpoint = new url.URL({
      host: "localhost",
      port: 8080,
      protocol: "http",
      pathPrefix: "api",
    });
    expect(endpoint.child("test").replace({ protocol: "https" }).toString()).toEqual(
      "https://localhost:8080/api/test",
    );
  });

  test("URL - bracket an IPv6 host", () => {
    const endpoint = new url.URL({ host: "::1", port: 9090, protocol: "http" });
    expect(endpoint.toString()).toEqual("http://[::1]:9090");
  });

  test("URL - keep an already bracketed IPv6 host", () => {
    const endpoint = new url.URL({ host: "[fe80::1]", port: 9090, protocol: "http" });
    expect(endpoint.child("api").toString()).toEqual("http://[fe80::1]:9090/api");
  });

  test("URL - keep an IPv4 host unbracketed", () => {
    const endpoint = new url.URL({ host: "127.0.0.1", port: 9090, protocol: "http" });
    expect(endpoint.toString()).toEqual("http://127.0.0.1:9090");
  });
});

describe("buildQueryString", () => {
  test("should join the entries with a leading question mark", () => {
    expect(url.buildQueryString({ a: "1", b: "2" })).toEqual("?a=1&b=2");
  });

  test("should prepend the prefix to each key", () => {
    expect(url.buildQueryString({ a: "1", b: "2" }, "ctx")).toEqual("?ctxa=1&ctxb=2");
  });

  test("should skip null and undefined values", () => {
    expect(url.buildQueryString({ a: null, b: "2", c: undefined })).toEqual("?b=2");
  });

  test("should keep an empty string value", () => {
    expect(url.buildQueryString({ a: "" })).toEqual("?a=");
  });

  test("should percent-encode keys and values", () => {
    expect(
      url.buildQueryString({ "Content-Type": "application/json", "a&b": "x=y" }),
    ).toEqual("?Content-Type=application%2Fjson&a%26b=x%3Dy");
  });

  test("should encode a space as a plus", () => {
    expect(url.buildQueryString({ Authorization: "Bearer token" })).toEqual(
      "?Authorization=Bearer+token",
    );
  });

  test("should round trip through URLSearchParams", () => {
    const record = { token: "a+b c/d?e&f=g" };
    const parsed = new URLSearchParams(url.buildQueryString(record));
    expect(parsed.get("token")).toEqual(record.token);
  });

  test("should return a lone question mark for an empty record", () => {
    expect(url.buildQueryString({})).toEqual("?");
  });
});

describe("formatAddress", () => {
  test("should put an IPv6 host in brackets", () => {
    expect(url.formatAddress("fe80::1", 9090)).toEqual("[fe80::1]:9090");
  });

  test("should keep the brackets of an IPv6 host that has them", () => {
    expect(url.formatAddress("[fe80::1]", 9090)).toEqual("[fe80::1]:9090");
  });

  test("should leave a hostname and an IPv4 host as they are", () => {
    expect(url.formatAddress("localhost", 9090)).toEqual("localhost:9090");
    expect(url.formatAddress("127.0.0.1", 9090)).toEqual("127.0.0.1:9090");
  });
});
