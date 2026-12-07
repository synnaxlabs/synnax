// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { net } from "@/net";

describe("hostZ", () => {
  it("should hold the host rule of both an address and an endpoint", () => {
    expect(net.hostZ.safeParse("plc:502").success).toBe(false);
    expect(net.addressZ.safeParse({ host: "plc:502" }).success).toBe(false);
    expect(net.endpointZ.safeParse({ host: "plc:502", port: 502 }).success).toBe(false);
    expect(net.hostZ.parse("fe80::1%eth0")).toBe("fe80::1%eth0");
  });
});

describe("addressZ", () => {
  it("should parse an address with no port", () => {
    expect(net.addressZ.parse({ host: "kafka.example.com" })).toEqual({
      host: "kafka.example.com",
    });
  });

  it("should parse an address with a port", () => {
    expect(net.addressZ.parse({ host: "10.0.0.2", port: 502 })).toEqual({
      host: "10.0.0.2",
      port: 502,
    });
  });

  const VALID_HOSTS: [string, string][] = [
    ["a hostname", "kafka.example.com"],
    ["a single label", "localhost"],
    ["a trailing dot", "example.com."],
    ["an underscore label", "_srv.example.com"],
    ["an IPv4 address", "192.168.1.10"],
    ["the IPv4 any address", "0.0.0.0"],
    ["the top IPv4 address", "255.255.255.255"],
    ["an IPv6 address", "fe80::1"],
    ["a full IPv6 address", "2001:0db8:0000:0000:0000:ff00:0042:8329"],
    ["the IPv6 loopback", "::1"],
    ["the IPv6 any address", "::"],
    ["an IPv6 zone", "fe80::1%eth0"],
    ["an IPv4-mapped IPv6 address", "::ffff:10.0.0.1"],
    ["an IPv6 address with an IPv4 tail", "64:ff9b::192.0.2.33"],
    ["a group between :: and an IPv4 tail", "64:ff9b::1:192.0.2.33"],
    ["five groups before :: and an IPv4 tail", "1:2:3:4:5::1.2.3.4"],
    ["a single label that starts with a digit", "3dprinter"],
    ["a last label with digits and a hyphen", "plc.1756-enbt"],
  ];
  it.each(VALID_HOSTS)("should accept %s", (_, host) => {
    expect(net.addressZ.parse({ host })).toEqual({ host });
  });

  const INVALID_HOSTS: [string, string][] = [
    ["a scheme", "tcp://plc.example.com"],
    ["a port", "plc.example.com:502"],
    ["a path", "plc.example.com/a"],
    ["a blank", "  "],
    ["an IPv4 octet over 255", "999.999.999.999"],
    ["too few IPv4 octets", "1.2.3"],
    ["two IPv6 gaps", "1::2::3"],
    ["nine IPv6 groups", "1:2:3:4:5:6:7:8:9"],
    ["brackets", "[::1]"],
    ["an empty label", "a..b"],
    ["a leading dot", ".example.com"],
    ["a leading hyphen", "-plc.example.com"],
    ["a trailing hyphen", "plc-.example.com"],
    ["a label over 63 characters", `${"a".repeat(64)}.com`],
    ["an all-digit last label", "plc.123"],
    ["an all-digit single label", "123"],
    ["six groups and :: before an IPv4 tail", "1:2:3:4:5:6::1.2.3.4"],
    ["an empty zone", "fe80::1%"],
    ["a zone on IPv4", "10.0.0.1%eth0"],
  ];
  it.each(INVALID_HOSTS)("should reject a host with %s", (_, host) => {
    expect(net.addressZ.safeParse({ host }).success).toBe(false);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["no host", {}],
    ["an empty host", { host: "" }],
    ["a host over 253 characters", { host: "a".repeat(254) }],
    ["port 0", { host: "plc", port: 0 }],
    ["a port over 65535", { host: "plc", port: 65536 }],
  ];
  it.each(INVALID)("should reject %s", (_, address) => {
    expect(net.addressZ.safeParse(address).success).toBe(false);
  });

  it("should report only that an empty host is required", () => {
    const result = net.addressZ.safeParse({ host: "" });
    expect(result.error?.issues.map(({ message }) => message)).toEqual([
      "Host is required",
    ]);
  });
});

describe("endpointZ", () => {
  it("should parse a host and a port", () => {
    expect(net.endpointZ.parse({ host: "fe80::1%eth0", port: 502 })).toEqual({
      host: "fe80::1%eth0",
      port: 502,
    });
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["no host", { port: 502 }],
    ["a host with a port", { host: "plc:502", port: 502 }],
    ["a bracketed host", { host: "[::1]", port: 502 }],
    ["no port", { host: "plc" }],
    ["a host over 253 characters", { host: "a".repeat(254), port: 502 }],
    ["port 0", { host: "plc", port: 0 }],
  ];
  it.each(INVALID)("should reject %s", (_, endpoint) => {
    expect(net.endpointZ.safeParse(endpoint).success).toBe(false);
  });
});

describe("bindAddressZ", () => {
  const VALID: [string, Record<string, unknown>][] = [
    ["nothing", {}],
    ["an IPv4 address", { host: "10.0.0.1" }],
    ["the IPv6 any address", { host: "::" }],
    ["an IPv6 address with a zone", { host: "fe80::1%eth0" }],
    ["a port", { port: 5000 }],
  ];
  it.each(VALID)("should accept %s", (_, bind) => {
    expect(net.bindAddressZ.parse(bind)).toEqual(bind);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["a hostname", { host: "localhost" }],
    ["a bracketed IPv6 address", { host: "[::1]" }],
    ["an IPv4 octet over 255", { host: "10.0.0.256" }],
    ["an empty host", { host: "" }],
    ["port 0", { port: 0 }],
  ];
  it.each(INVALID)("should reject %s", (_, bind) => {
    expect(net.bindAddressZ.safeParse(bind).success).toBe(false);
  });
});
