// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { check, type Lookups, type Served, type Target } from "@/util/deploy/check";

const ROOT = "docs.synnaxlabs.com";

// Each host maps to what it serves, and each ref to the commits it holds.
const lookups = (
  served: Record<string, Served>,
  holds: Record<string, string[]> = {},
): Lookups => ({
  served: async (host) => served[host] ?? null,
  holds: async (ref, base) => holds[ref]?.includes(base) ?? false,
});

const target = (overrides: Partial<Target> = {}): Target => ({
  version: "0.62",
  ref: "release/0.62",
  commit: "head62",
  host: ROOT,
  refs: { "0.62": "release/0.62" },
  ...overrides,
});

describe("check", () => {
  it("should pass a host that serves nothing it records", async () => {
    expect(await check(target(), lookups({}))).toBeNull();
  });

  describe("same version", () => {
    const served = { [ROOT]: { version: "0.62", commit: "side" } };

    it("should pass a commit that holds the served commit", async () => {
      expect(await check(target(), lookups(served, { head62: ["side"] }))).toBeNull();
    });

    it("should refuse a commit that lacks the served commit", async () => {
      expect(await check(target(), lookups(served))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now",
      );
    });

    it("should compare the checked-out commit, not the ref", async () => {
      const holds = { "release/0.62": ["side"] };
      expect(await check(target(), lookups(served, holds))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now",
      );
    });
  });

  describe("another version", () => {
    const served = { [ROOT]: { version: "0.62", commit: "side" } };
    const newTrain = target({
      version: "0.63",
      ref: "core/v0.63.0",
      commit: "head63",
      refs: { "0.63": "core/v0.63.0", "0.62": "release/0.62" },
    });

    it("should pass when the moved train's ref holds the served commit", async () => {
      const holds = { "release/0.62": ["side"] };
      expect(await check(newTrain, lookups(served, holds))).toBeNull();
    });

    it("should refuse when the moved train's ref lacks the served commit", async () => {
      expect(await check(newTrain, lookups(served))).toEqual(
        "0.62 at release/0.62 lacks side, which docs.synnaxlabs.com serves now, and " +
          "0.63 moves 0.62 to its own host",
      );
    });

    it("should pass a train with no ref, such as a frozen one", async () => {
      const frozen = { [ROOT]: { version: "0.61", commit: "old" } };
      expect(await check(newTrain, lookups(frozen))).toBeNull();
    });
  });
});
