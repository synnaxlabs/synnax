// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Size } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { PRETEND_SETTINGS, pretendSnapshot } from "@/native/testutil";

import blockedPorts from "../../../core/testdata/manager/blocked_ports.json";

const read = (state: Partial<installation.State>): Core.Settings | undefined =>
  Core.readSettings(pretendSnapshot("running", { state }).state);

const USED: Core.Settings = {
  port: 9090,
  encryption: false,
  networks: "all",
  diskReserve: 1000,
  driver: true,
  verbose: false,
  consoleUpdates: false,
};

describe("settings", () => {
  describe("Core.readSettings", () => {
    it("should read what the Core uses", () => {
      expect(read({})).toEqual(USED);
    });

    it("should read the reserve of the settings before the one of the disk", () => {
      const settings = { ...PRETEND_SETTINGS, diskReserve: Size.gigabytes(5) };
      expect(read({ settings })?.diskReserve).toBe(5000);
    });

    it("should round a reserve that the Core picked to a megabyte", () => {
      const disk = {
        telemetry: Size.ZERO,
        free: Size.gigabytes(5),
        size: Size.gigabytes(16),
        reserve: Size.bytes(799_999_999),
      };
      expect(read({ disk })?.diskReserve).toBe(800);
      expect(read({ disk: undefined })?.diskReserve).toBeUndefined();
    });

    it("should leave out a listener that only the file can change", () => {
      expect(read({ settings: { driver: true, verbose: true } })).toEqual({
        ...USED,
        verbose: true,
        port: undefined,
        encryption: undefined,
        networks: undefined,
      });
    });

    it("should read nothing of a Core that reported no settings", () => {
      expect(read({ settings: undefined })).toBeUndefined();
      expect(Core.readSettings(undefined)).toBeUndefined();
    });
  });

  describe("Core.diffSettings", () => {
    it("should return only the values that differ", () => {
      const next = { port: 9091, driver: true, verbose: true, consoleUpdates: false };
      expect(Core.diffSettings(USED, next)).toEqual({ port: 9091, verbose: true });
    });

    it("should leave out a value that the page cannot know", () => {
      expect(Core.diffSettings({ ...USED, port: undefined }, { port: 9091 })).toEqual(
        {},
      );
    });
  });

  describe("Core.isSaved", () => {
    it.each<[Core.Settings, boolean]>([
      [{}, false],
      [{ port: 9091 }, false],
      [{ port: 9090, verbose: true }, false],
      [{ port: 9090, verbose: false }, true],
    ])("should tell for %o: %s", (changes, saved) => {
      expect(Core.isSaved(USED, changes)).toBe(saved);
    });
  });

  describe("Core.isPortBlocked", () => {
    it("should block the same ports as the Core, and no other", () => {
      const ports = Array.from({ length: 65536 }, (_, port) => port);
      expect(ports.filter((port) => Core.isPortBlocked({ port }))).toEqual(
        blockedPorts,
      );
    });

    it("should not block a port that the page cannot know", () => {
      expect(Core.isPortBlocked({})).toBe(false);
    });
  });

  describe("Core.mustRestart", () => {
    it.each<[Core.Settings, boolean]>([
      [{}, false],
      [{ consoleUpdates: true }, false],
      [{ consoleUpdates: true, verbose: true }, true],
      [{ port: 9091 }, true],
      [{ driver: false }, true],
      [{ diskReserve: 0 }, true],
    ])("should tell for %o: %s", (changes, restarts) => {
      expect(Core.mustRestart(changes)).toBe(restarts);
    });
  });
});
