// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import {
  PRETEND_DISK,
  PRETEND_NEW,
  PRETEND_SHARED,
  pretendCopy,
  pretendMove,
  pretendOlder,
  pretendSnapshot,
} from "@/native/testutil";

const BLOCKED: Partial<installation.State> = {
  ...PRETEND_NEW,
  cause: { type: "port_in_use", message: "raw", port: 9090 },
};

const withDisk = (free: Size, reserve: Size = Size.gigabytes(1)): Core.Snapshot =>
  pretendSnapshot("running", { state: { disk: { ...PRETEND_DISK, free, reserve } } });

describe("older data", () => {
  describe("Core.offersOlder", () => {
    it("should offer it until the first setup ends", () => {
      expect(Core.offersOlder(pretendSnapshot("running", { state: PRETEND_NEW }))).toBe(
        true,
      );
      expect(Core.offersOlder(pretendSnapshot("running"))).toBe(false);
    });

    it("should offer it while the older Core holds the port", () => {
      expect(Core.offersOlder(pretendSnapshot("failed", { state: BLOCKED }))).toBe(
        true,
      );
      const other = { ...BLOCKED, cause: { type: "other", message: "raw" } as const };
      expect(Core.offersOlder(pretendSnapshot("failed", { state: other }))).toBe(false);
    });

    it("should not offer it to a Core with data that keeps the shared password", () => {
      const state = { setup: { username: "synnax", shared: true } };
      expect(Core.offersOlder(pretendSnapshot("running", { state }))).toBe(false);
    });

    it("should offer it again after a copy that failed, not during or after one", () => {
      const offers = (phase: installation.Move["phase"]): boolean =>
        Core.offersOlder(
          pretendSnapshot("running", {
            state: PRETEND_NEW,
            snapshot: { move: pretendCopy({ phase }) },
          }),
        );
      expect(offers("failed")).toBe(true);
      expect(offers("copying")).toBe(false);
      // The state can still have the setup of the Core before the copy.
      expect(offers("done")).toBe(false);
    });
  });

  describe("Core.awaitsOlder", () => {
    it("should wait with a new Core, not with one that records", () => {
      const snapshot = { move: pretendCopy() };
      const fresh = pretendSnapshot("running", { state: PRETEND_NEW, snapshot });
      expect(Core.awaitsOlder(fresh)).toBe(true);
      expect(Core.awaitsOlder(pretendSnapshot("running", { snapshot }))).toBe(false);
      expect(Core.awaitsOlder(pretendSnapshot("moving", { snapshot }))).toBe(true);
    });

    it("should not wait for a move to another folder", () => {
      const snapshot = { move: pretendMove() };
      expect(Core.awaitsOlder(pretendSnapshot("moving", { snapshot }))).toBe(false);
    });
  });

  describe("Core.findShortage", () => {
    it("should count what the Core keeps free", () => {
      const data = pretendOlder({ size: Size.gigabytes(48) });
      expect(Core.findShortage(data, withDisk(Size.gigabytes(49)))).toBeNull();
      const needed = Core.findShortage(data, withDisk(Size.gigabytes(48)));
      expect(needed?.toString("semantic")).toBe("49 GB");
    });

    it("should not stop the person when the size or the disk is not known", () => {
      const small = withDisk(Size.gigabytes(1));
      expect(Core.findShortage(pretendOlder({ size: undefined }), small)).toBeNull();
      const unknown = pretendSnapshot("running", { state: { disk: undefined } });
      expect(Core.findShortage(pretendOlder(), unknown)).toBeNull();
    });
  });

  describe("Core.staysLocal", () => {
    it("should tell only when nobody knows how the older Core listened", () => {
      const fresh = pretendSnapshot("running", { state: PRETEND_NEW });
      const unknown = pretendOlder({ listen: undefined });
      expect(Core.staysLocal(unknown, fresh)).toBe(true);
      expect(Core.staysLocal(pretendOlder(), fresh)).toBe(false);
      const shared = pretendSnapshot("running", { state: PRETEND_SHARED });
      expect(Core.staysLocal(unknown, shared)).toBe(false);
    });
  });

  describe("Core.shortenPath", () => {
    it.each([
      ["/Users/ana/Desktop/synnax-data", "/Users/ana", "~/Desktop/synnax-data"],
      ["/Users/anabel/synnax-data", "/Users/ana", "/Users/anabel/synnax-data"],
      ["/Volumes/Archive/synnax-data", "/Users/ana", "/Volumes/Archive/synnax-data"],
      ["/Users/ana/synnax-data", null, "/Users/ana/synnax-data"],
      ["C:\\Users\\ana\\synnax-data", "C:\\Users\\ana", "C:\\Users\\ana\\synnax-data"],
    ])("should write %s in the home %s as %s", (path, home, expected) => {
      expect(Core.shortenPath(path, home)).toBe(expected);
    });
  });

  describe("Core.describeUse", () => {
    const now = new TimeStamp(new Date(2026, 11, 29, 9, 30));
    const describeAt = (written: TimeStamp): string =>
      Core.describeUse(pretendOlder({ written }), now);

    it("should name the day as a person does", () => {
      expect(describeAt(now.sub(TimeSpan.hours(2)))).toBe("48 GB, last used today");
      expect(describeAt(now.sub(TimeSpan.hours(12)))).toBe(
        "48 GB, last used yesterday",
      );
      expect(describeAt(new TimeStamp(new Date(2026, 10, 3, 12)))).toBe(
        "48 GB, last used Nov 3",
      );
      expect(describeAt(new TimeStamp(new Date(2025, 10, 3, 12)))).toBe(
        "48 GB, last used Nov 3, 2025",
      );
    });

    it("should leave out a size that is not known", () => {
      expect(
        Core.describeUse(pretendOlder({ size: undefined, written: now }), now),
      ).toBe("Last used today");
    });
  });
});
