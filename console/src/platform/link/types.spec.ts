// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Link } from "@/platform/link";

const BASE = "https://core.example.com/console/?tab=2#top";
const RANGE: resource.ID = { type: "range", key: "r1" };

describe("Link.createDesktop", () => {
  it("should name the cluster alone", () => {
    expect(Link.createDesktop("c1")).toBe("synnax://cluster/c1");
  });

  it("should name the resource in the cluster", () => {
    expect(Link.createDesktop("c1", RANGE)).toBe("synnax://cluster/c1/range/r1");
  });
});

describe("Link.createWeb", () => {
  it("should be the Console's address alone without a resource", () => {
    expect(Link.createWeb(BASE)).toBe("https://core.example.com/console/");
  });

  it("should name the resource on the Console at the base address", () => {
    expect(Link.createWeb(BASE, RANGE)).toBe(
      "https://core.example.com/console/?type=range&key=r1",
    );
  });
});

describe("Link.parse", () => {
  it("should parse a desktop link to a cluster", () => {
    expect(Link.parse("synnax://cluster/c1")).toEqual({ clusterKey: "c1" });
  });

  it("should parse a desktop link to a resource", () => {
    expect(Link.parse("synnax://cluster/c1/range/r1")).toEqual({
      clusterKey: "c1",
      resource: RANGE,
    });
  });

  it("should parse the web link that createWeb makes", () => {
    expect(Link.parse(Link.createWeb(BASE, RANGE))).toEqual({ resource: RANGE });
  });

  it.each([
    ["text that is not a URL", "not-a-synnax-link"],
    ["a desktop link with two parts", "synnax://cluster/c1/range"],
    ["a desktop link with four parts", "synnax://cluster/c1/range/r1/x"],
    ["a desktop link with no cluster", "synnax://cluster/"],
    ["an address with no resource", "https://core.example.com/?tab=2"],
    ["a web link with a type and no key", "https://core.example.com/?type=range"],
    ["a web link with an empty key", "https://core.example.com/?type=range&key="],
  ])("should return null for %s", (_, url) => {
    expect(Link.parse(url)).toBeNull();
  });
});

describe("Link.strip", () => {
  it("should remove only the link parameters", () => {
    expect(Link.strip("https://core.example.com/?type=range&key=r1&tab=2")).toBe(
      "https://core.example.com/?tab=2",
    );
  });
});
