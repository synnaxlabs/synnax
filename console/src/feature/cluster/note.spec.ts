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

import type { Member } from "@/feature/cluster/members";
import { noteOf } from "@/feature/cluster/note";

const NOW = TimeStamp.now();

const withFailedBackup = (member: Partial<Member> = {}): Member => {
  const key = uuid.create();
  return {
    key,
    name: "Turbine hall",
    state: "connected",
    message: "Connected",
    failed: [],
    kept: [
      {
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
      },
    ],
    ...member,
  };
};

describe("noteOf", () => {
  it("should mark a Core whose backup failed", () => {
    expect(noteOf(withFailedBackup(), NOW)).toEqual({
      text: "Backup failed",
      variant: "error",
    });
  });

  it("should say since when a Core is away before a failed backup", () => {
    const since = NOW.sub(TimeSpan.minutes(5));
    const away = withFailedBackup({ state: "disconnected", since });
    expect(noteOf(away, NOW).text).toMatch(/^Since /);
  });
});
