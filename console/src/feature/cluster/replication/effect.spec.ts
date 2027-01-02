// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication } from "@synnaxlabs/client";
import { Rate, Size, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  effectOf,
  newDataText,
  NONE,
  savedDataText,
  stoppedText,
  sumEffects,
} from "@/feature/cluster/replication/effect";

const ALL: replication.Samples = { type: "all" };
const AVERAGES: replication.Samples = {
  type: "reduced",
  rate: Rate.hz(10),
  aggregation: "average",
};
const RULE = uuid.create();

const preview = (...changes: replication.Change[]): replication.Preview => ({
  changes,
  stopped: 0,
  nearer: [],
  size: Size.gigabytes(2),
  lastHour: Size.megabytes(36),
});

const fresh: replication.Change = { channels: 3 };
const copied = (samples: replication.Samples): replication.Change => ({
  channels: 2,
  rule: RULE,
  samples,
});

describe("effect", () => {
  it.each([
    { title: "new channels", changes: [fresh], samples: ALL, saved: "2 GB" },
    {
      title: "new channels in less detail",
      changes: [fresh],
      samples: AVERAGES,
      saved: "up to 2 GB",
    },
    {
      title: "channels that are copied like this already",
      changes: [copied(AVERAGES)],
      samples: AVERAGES,
      saved: "No change",
    },
    {
      title: "channels of which some are copied already",
      changes: [fresh, copied(ALL)],
      samples: ALL,
      saved: "up to 2 GB",
    },
    {
      title: "channels that get more detail",
      changes: [copied(AVERAGES)],
      samples: ALL,
      saved: "up to 2 GB",
    },
    { title: "no channels", changes: [], samples: ALL, saved: "No change" },
  ])("should say the saved data of $title", ({ changes, samples, saved }) => {
    expect(savedDataText(effectOf(preview(...changes), samples))).toBe(saved);
  });

  it("should say the new data of a second, as a limit when it is reduced", () => {
    expect(newDataText(effectOf(preview(fresh), ALL))).toBe("10 KB/s");
    expect(newDataText(effectOf(preview(fresh), AVERAGES))).toBe("up to 10 KB/s");
    expect(newDataText(NONE)).toBe("0 B/s");
  });

  it("should add up what several Cores send", () => {
    const sum = sumEffects([
      effectOf(preview(fresh), ALL),
      effectOf({ ...preview(copied(ALL)), stopped: 1 }, ALL),
    ]);
    expect(sum.channels).toBe(5);
    expect(newDataText(sum)).toBe("20 KB/s");
    // The second Core sends its saved data already.
    expect(savedDataText(sum)).toBe("2 GB");
    expect(stoppedText(sum, "Office")).toBe(
      "1 channel stops. Its samples stay on Office.",
    );
  });

  it("should say nothing when no channel stops", () => {
    expect(stoppedText(NONE, "Office")).toBeNull();
    expect(stoppedText({ ...NONE, stopped: 4 }, "Office")).toBe(
      "4 channels stop. Their samples stay on Office.",
    );
  });
});
