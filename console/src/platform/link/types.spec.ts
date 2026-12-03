// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { Link } from "@/platform/link";

const RANGE: resource.ID = { type: "range", key: "r1" };

describe("Link.create", () => {
  const original = window.location.href;
  beforeEach(() => window.history.replaceState(null, "", "/console/?tab=2#top"));
  afterEach(() => window.history.replaceState(null, "", original));

  it("should be the Console's address alone without a resource", () => {
    expect(Link.create("c1")).toBe(`${window.location.origin}/console/`);
  });

  it("should name the resource on the Console's address", () => {
    expect(Link.create("c1", RANGE)).toBe(
      `${window.location.origin}/console/?type=range&key=r1`,
    );
  });

  it("should make a link that parses back to the resource", () => {
    expect(Link.parse(Link.create("c1", RANGE))).toEqual({ resource: RANGE });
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

  it("should parse a web link to a resource", () => {
    expect(Link.parse("https://core.example.com/?type=range&key=r1&tab=2")).toEqual({
      resource: RANGE,
    });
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
