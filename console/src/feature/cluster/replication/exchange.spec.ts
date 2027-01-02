// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { replication } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { OpenCore } from "@/feature/cluster/replication/Cores";
import { EVERYTHING } from "@/feature/cluster/replication/draft";
import {
  type Answered,
  holdersOf,
  pickText,
  sharedQuestions,
} from "@/feature/cluster/replication/exchange";

const client = createTestClient();
const TEST: replication.ProjectTarget = {
  type: "existing",
  key: uuid.create(),
  name: "Test",
};
const OTHER: replication.ProjectTarget = { type: "made", name: "Other" };

const createCore = (name: string): OpenCore => ({
  key: name,
  cluster: uuid.create(),
  name,
  client,
  reading: null,
});

const OFFICE = createCore("Office");

/** A Core that sends projects of the given names, each to a project of Office. */
const createSender = (
  name: string,
  projects: Record<string, replication.ProjectTarget>,
): Answered => ({
  request: {
    key: `${name}/Office`,
    from: createCore(name),
    to: OFFICE,
    client,
    link: uuid.create(),
    choice: EVERYTHING,
    samples: { type: "all" },
  },
  previews: Object.entries(projects).map(([project, to]) => ({
    project: uuid.create(),
    name: project,
    channels: 10,
    to,
    taken: 0,
  })),
});

const PUMPS = createSender("Pump room", { Test: TEST });
const TANKS = createSender("Tank farm", { Test: TEST, Other: OTHER });
const BOILERS = createSender("Boiler house", { "Test 2": TEST });

const createShared = (count: number, senders: number[]): replication.SharedPaths => ({
  to: TEST,
  count,
  first: "Valves.open",
  senders,
});

describe("sharedQuestions", () => {
  it("should ask for the project of the second Core only", () => {
    const questions = sharedQuestions([PUMPS, TANKS], [createShared(3, [0, 1])]);
    const [{ project }] = TANKS.previews;
    expect(questions).toEqual([
      {
        key: `Tank farm/Office/${project}`,
        pair: TANKS.request,
        project,
        text:
          "Pump room and Tank farm have 3 paths in common in Test on Office. " +
          "Choose another project there for Test on Tank farm.",
        reason: "Only one Core can send to a path. The first one is `Valves.open`.",
      },
    ]);
  });

  it("should ask for each Core but the first that has the paths", () => {
    const shared = [createShared(1, [0, 2])];
    const questions = sharedQuestions([PUMPS, TANKS, BOILERS], shared);
    expect(questions.map(({ text, reason }) => [text, reason])).toEqual([
      [
        "Pump room and Boiler house have 1 path in common in Test on Office. " +
          "Choose another project there for Test 2 on Boiler house.",
        "Only one Core can send to `Valves.open`.",
      ],
    ]);
  });
});

describe("a project that has copies already", () => {
  const ENGINE = { key: uuid.create(), name: "Engine 1.2" };
  const HALL = { key: uuid.create(), name: "Hall" };
  const options = [ENGINE, HALL];

  it("should find where the copies of the given channels are", () => {
    const copyOf = (channel: number, project?: string) => ({
      project,
      origin: { core: uuid.create(), channel, reduced: false },
    });
    const copies = [copyOf(1, ENGINE.key), copyOf(7, HALL.key), copyOf(2)];
    expect(holdersOf([{ key: 1 }], copies, options)).toEqual([ENGINE]);
    expect(holdersOf([{ key: 1 }, { key: 2 }], copies, options)).toEqual([
      ENGINE,
      { name: "the Global channels" },
    ]);
  });

  it("should say that the copies stay when a person picks another project", () => {
    expect(pickText({ options, holders: [ENGINE] }, HALL.key)).toBe(
      "New copies go to Hall. Copies that are there already stay in Engine 1.2.",
    );
  });

  it.each([
    { title: "before a pick", holders: [ENGINE], pick: undefined },
    { title: "with no copies", holders: [], pick: HALL.key },
    { title: "when they are in the picked one", holders: [HALL], pick: HALL.key },
  ])("should say nothing $title", ({ holders, pick }) => {
    expect(pickText({ options, holders }, pick)).toBeUndefined();
  });
});
