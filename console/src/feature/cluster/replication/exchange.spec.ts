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
import { Rate, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import type { OpenCore } from "@/feature/cluster/replication/Cores";
import { EVERYTHING } from "@/feature/cluster/replication/draft";
import {
  type Answered,
  holdersOf,
  pickText,
  savePicks,
  savePolicy,
  sharedQuestions,
  takenQuestions,
} from "@/feature/cluster/replication/exchange";
import { createWaitingLink, deleteMade } from "@/platform/core-link/testutil";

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

describe("takenQuestions", () => {
  const ask = (...changes: Partial<replication.ProjectPreview>[]) => {
    const { request, previews } = createSender("Pump room", {
      Test: TEST,
      Other: TEST,
    });
    return takenQuestions({
      request,
      previews: previews.map((preview, i) => ({ ...preview, ...changes[i] })),
    }).map(({ text, reason }) => [text, reason]);
  };
  const GONE: Partial<replication.ProjectPreview> = {
    to: { type: "gone" },
    taken: 10,
    first: { path: "Valves.open", reason: "The project does not exist." },
  };
  const GONE_QUESTION = [
    "The project chosen for Test no longer exists on Office, or Office does not show " +
      "it to Pump room. Choose another project.",
    undefined,
  ];

  it("should ask nothing when every path is free", () => {
    expect(ask()).toEqual([]);
  });

  it("should ask for a project that is gone, also with no taken path", () => {
    expect(ask(GONE)).toEqual([GONE_QUESTION]);
    expect(ask({ to: { type: "gone" } })).toEqual([GONE_QUESTION]);
  });

  it("should ask twice for a gone project beside one with a taken path", () => {
    const first = { path: "Valves.open", reason: "A channel has this path." };
    expect(ask(GONE, { taken: 2, first })).toEqual([
      GONE_QUESTION,
      [
        "2 of 10 channels of Other on Pump room cannot have their path on Office. " +
          "Choose another project there.",
        "`Valves.open`: A channel has this path.",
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

describe("savePolicy", () => {
  const ALL: replication.Samples = { type: "all" };
  const FEWER: replication.Samples = {
    type: "reduced",
    rate: Rate.hz(1),
    aggregation: "average",
  };
  const everythingOf = (core: string): replication.policy.Source => ({
    core,
    everything: true,
    targets: [],
    except: [],
  });

  const createStored = async (): Promise<replication.policy.Policy> => {
    const made = await client.replication.policies.create({
      cores: [everythingOf(uuid.create())],
      samples: ALL,
    });
    onTestFinished(async () => await client.replication.policies.delete(made.key));
    return made;
  };

  const retrieve = async ({ key }: replication.policy.Policy) => {
    const { every, cores, samples } = await client.replication.policies.retrieve({
      key,
    });
    return { every, cores, samples };
  };

  it("should keep what another person copies when only the detail changes", async () => {
    const before = await createStored();
    const other = { every: false, cores: [everythingOf(uuid.create())] };
    await savePolicy(client, other, ALL, before);
    await savePolicy(client, before, FEWER, before);
    expect(await retrieve(before)).toEqual({ ...other, samples: FEWER });
  });

  it("should store what is copied whole, with no mix of two saves", async () => {
    const before = await createStored();
    const other = { every: false, cores: [everythingOf(uuid.create())] };
    await savePolicy(client, other, ALL, before);
    await savePolicy(client, { every: true, cores: [] }, ALL, before);
    expect(await retrieve(before)).toEqual({ every: true, cores: [], samples: ALL });
  });
});

describe("savePicks", () => {
  it("should put the picks over the ones before and keep the rest", async () => {
    const name = `Pump room ${uuid.create()}`;
    const { key: link } = await createWaitingLink(client, name);
    onTestFinished(async () => await deleteMade(client, [name]));
    const [kept, moved] = [uuid.create(), uuid.create()];
    const there = uuid.create();
    const [destination] = await client.replication.retrieveDestinations({
      links: [link],
    });
    const before = {
      ...destination,
      keepDeleted: true,
      projects: [
        { project: kept, there },
        { project: moved, there },
      ],
    };
    await client.replication.setDestination(before);
    const picked = { project: moved, there: uuid.create() };
    await savePicks({ ...PUMPS.request, link }, [picked]);
    const [after] = await client.replication.retrieveDestinations({ links: [link] });
    expect(after).toEqual({ ...before, projects: [{ project: kept, there }, picked] });
  });
});
