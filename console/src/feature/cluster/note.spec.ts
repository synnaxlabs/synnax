// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, status } from "@synnaxlabs/client";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { Kept } from "@/feature/cluster/members";
import { noteOf } from "@/feature/cluster/note";
import { createLoad, createMember } from "@/feature/cluster/testutil";

const NOW = TimeStamp.now();

const createFailedBackup = (): Kept => {
  const key = uuid.create();
  return {
    on: { key: "here", name: "Test control" },
    link: key,
    backups: { interval: TimeSpan.days(1), keep: 7 },
    status: status.create<typeof link.backup.statusDetailsZ>({
      key,
      name: "Turbine hall",
      variant: "error",
      message: "Not allowed",
      time: NOW,
      details: link.backup.statusDetailsZ.parse({ link: key }),
    }),
  };
};

describe("noteOf", () => {
  const load = createLoad({ diskFullIn: TimeSpan.hours(6) });
  const since = NOW.sub(TimeSpan.minutes(5));

  it("should say failed tasks before a disk that fills", () => {
    const failed = [status.create({ variant: "error", message: "Failed" })];
    expect(noteOf(createMember("Pump room", { failed, load }), NOW)).toEqual({
      text: "1 task failed",
      short: "1 failed",
      variant: "error",
    });
  });

  it("should say a disk that fills before the time since when", () => {
    const { text } = noteOf(createMember("Pump room", { load, since }), NOW);
    expect(text).toBe("Disk full in 6 h");
  });

  it("should say since when a Core is away", () => {
    const { text } = noteOf(createMember("Pump room", { since }), NOW);
    expect(text).toMatch(/^Since /);
  });

  it("should mark a Core whose backup failed", () => {
    const kept = [createFailedBackup()];
    expect(noteOf(createMember("Turbine hall", { kept }), NOW)).toEqual({
      text: "Backup failed",
      variant: "error",
    });
  });

  it("should say since when a Core is away before a failed backup", () => {
    const away = createMember("Turbine hall", {
      kept: [createFailedBackup()],
      state: "disconnected",
      since,
    });
    expect(noteOf(away, NOW).text).toMatch(/^Since /);
  });
});
