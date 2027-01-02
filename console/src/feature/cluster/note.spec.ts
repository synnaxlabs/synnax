// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { noteOf } from "@/feature/cluster/note";
import { createLoad, createMember } from "@/feature/cluster/testutil";

const NOW = TimeStamp.now();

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
});
