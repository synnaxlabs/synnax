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

  describe("Core.describeDates", () => {
    const now = new TimeStamp([2046, 1, 1], "UTC");
    const describeAt = (made: TimeSpan, left: TimeSpan): string | undefined =>
      Core.describeDates(
        {
          certificate: "",
          fingerprint: "",
          starts: now.sub(made),
          expires: now.add(left),
        },
        now,
      );

    it.each([
      ["from its start", TimeSpan.ZERO, TimeSpan.days(365)],
      ["until 60 days before its end", TimeSpan.days(365), TimeSpan.days(61)],
    ])("should say nothing %s", (_, made, left) => {
      expect(describeAt(made, left)).toBeUndefined();
    });

    it("should tell to check a clock that is behind", () => {
      expect(describeAt(TimeSpan.days(-1), TimeSpan.days(365))).toMatch(
        /^The date of this computer, \d{4}-\d\d-\d\d, is before the certificate was made, so no other computer can connect\. This computer still records data\. Check its date and time\.$/,
      );
    });

    it("should tell to replace it before it ends", () => {
      expect(describeAt(TimeSpan.days(365), TimeSpan.days(60))).toMatch(
        /^The certificate ends on \d{4}-\d\d-\d\d, and then no other computer can connect\. To replace it, see "Replace the CA" at docs\.synnaxlabs\.com\.$/,
      );
    });

    it("should tell to replace it after it ended", () => {
      expect(describeAt(TimeSpan.days(365), TimeSpan.ZERO)).toMatch(
        /^The certificate ended on \d{4}-\d\d-\d\d, so no other computer can connect\. This computer still records data\. To replace it, see "Replace the CA" at docs\.synnaxlabs\.com\.$/,
      );
    });
  });
});
