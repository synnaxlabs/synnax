// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { PRETEND_ENCRYPTED, PRETEND_SHARED, pretendSnapshot } from "@/native/testutil";

const encrypted = pretendSnapshot("running", { state: PRETEND_ENCRYPTED });
const shared = pretendSnapshot("running", { state: PRETEND_SHARED });

describe("connections", () => {
  describe("Core.readConnections", () => {
    it.each([
      ["an older install", pretendSnapshot(), false, true],
      ["a new install", encrypted, true, false],
      ["a new install that lets in others", shared, true, true],
    ])("should read the settings of %s", (_, snapshot, isEncrypted, otherComputers) => {
      expect(Core.readConnections(snapshot)).toEqual({
        encrypted: isEncrypted,
        otherComputers,
      });
    });

    it("should read nothing of a Core that does not run", () => {
      const crashed = pretendSnapshot("crashed", { state: PRETEND_SHARED });
      expect(Core.readConnections(crashed)).toBeUndefined();
    });

    it("should leave several addresses to the config file", () => {
      const [address] = PRETEND_SHARED.addresses ?? [];
      const state = { addresses: [address, { ...address, port: 9091 }] };
      const several = pretendSnapshot("running", { state });
      expect(Core.readConnections(several)).toBeUndefined();
    });
  });

  describe("Core.readAuthority", () => {
    it("should return it only when another computer needs it", () => {
      expect(Core.readAuthority(shared)).toEqual(PRETEND_SHARED.ca);
      expect(Core.readAuthority(encrypted)).toBeUndefined();
      expect(Core.readAuthority(pretendSnapshot())).toBeUndefined();
      const stopped = pretendSnapshot("stopped", { state: PRETEND_SHARED });
      expect(Core.readAuthority(stopped)).toBeUndefined();
    });
  });

  describe("Core.describeExpiry", () => {
    const now = new TimeStamp([2046, 1, 1], "UTC");
    const describeAt = (left: TimeSpan): string | undefined =>
      Core.describeExpiry(
        { certificate: "", fingerprint: "", expires: now.add(left) },
        now,
      );

    it("should say nothing until 60 days before the end", () => {
      expect(describeAt(TimeSpan.days(61))).toBeUndefined();
      expect(describeAt(TimeSpan.days(59))).toMatch(
        /^The CA certificate ends on \d{4}-\d\d-\d\d\. After that, no other computer can connect\./,
      );
    });

    it("should say what ended, and how to make a new one", () => {
      expect(describeAt(TimeSpan.days(-1))).toMatch(
        /^The CA certificate ended on \d{4}-\d\d-\d\d, so no other computer can connect\. To make a new one, stop the Core, delete ca\.crt and ca\.key/,
      );
    });
  });
});
