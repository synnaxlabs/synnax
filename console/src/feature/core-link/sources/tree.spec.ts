// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type group, type link } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Sources } from "@/feature/core-link/sources";

const HERE = "0197a0d4-0000-7000-8000-000000000001";
const OTHER = "0197a0d4-0000-7000-8000-000000000002";
const ENGINE = "0197a0d4-0000-7000-8000-000000000003";
const HOTFIRE = "0197a0d4-0000-7000-8000-000000000004";
const NOISY = "0197a0d4-0000-7000-8000-000000000005";
const VIBRATION = "0197a0d4-0000-7000-8000-000000000006";
const LAB = "0197a0d4-0000-7000-8000-000000000007";

const FOLDERS: group.Group[] = [
  {
    key: HOTFIRE,
    name: "Hotfire",
    scope: "channel",
    parent: { type: "project", key: ENGINE },
  },
  {
    key: NOISY,
    name: "Noisy",
    scope: "channel",
    parent: { type: "group", key: HOTFIRE },
  },
  {
    key: VIBRATION,
    name: "Vibration",
    scope: "channel",
    parent: { type: "project", key: ENGINE },
  },
  { key: LAB, name: "Lab", scope: "channel" },
];

const PROJECTS = new Map([[ENGINE, "Engine tests"]]);

type Overrides = Partial<channel.New & Pick<channel.Channel, "origin">>;

const make = (key: channel.Key, overrides: Overrides = {}): channel.Channel =>
  new channel.Channel({ key, name: `ch_${key}`, dataType: "float32", ...overrides });

const CHANNELS = [
  make(1, { project: ENGINE, group: HOTFIRE }),
  make(2, { project: ENGINE, group: HOTFIRE }),
  make(3, { project: ENGINE, group: NOISY }),
  make(4, { project: ENGINE, group: VIBRATION }),
  make(5, { project: ENGINE }),
  make(6, { group: LAB }),
  make(7),
];

const ROOT = Sources.build(CHANNELS, FOLDERS, PROJECTS);

const project: link.copy.Item = { type: "project", project: ENGINE };
const folder = (group: group.Key): link.copy.Item => ({ type: "group", group });
const channelItem = (channel: channel.Key): link.copy.Item => ({
  type: "channel",
  channel,
});

const source = (
  item: link.copy.Item | undefined,
  overrides: Partial<link.copy.Source> = {},
): link.copy.Source => ({ item, every: 1, excluded: false, ...overrides });

const lineOf = (sources: link.copy.Source[], item?: link.copy.Item): Sources.Line => {
  const line = Sources.toLines(ROOT, sources).get(Sources.keyOf(item));
  if (line == null) throw new Error("no such line");
  return line;
};

describe("Sources", () => {
  describe("build", () => {
    it("should put the projects first, then what is in no project", () => {
      expect(ROOT.branches.map(({ name }) => name)).toEqual(["Engine tests", "Lab"]);
      expect(ROOT.leaves.map(({ name }) => name)).toEqual(["ch_7"]);
    });

    it("should put a folder in its folder, and a channel in its project", () => {
      const [engine] = ROOT.branches;
      expect(engine.branches.map(({ name }) => name)).toEqual(["Hotfire", "Vibration"]);
      expect(engine.branches[0].branches.map(({ name }) => name)).toEqual(["Noisy"]);
      expect(engine.leaves.map(({ name }) => name)).toEqual(["ch_5"]);
    });

    it("should leave out a project with no channel", () => {
      const root = Sources.build([make(1)], [], PROJECTS);
      expect(root.branches).toEqual([]);
    });

    it("should keep the line of a project whose name is not known yet", () => {
      const root = Sources.build(CHANNELS, FOLDERS, new Map());
      expect(root.branches.map(({ key, name }) => [key, name])).toEqual([
        [Sources.keyOf(project), "Project"],
        [expect.any(String), "Lab"],
      ]);
      expect(Sources.toLines(root, []).get(Sources.keyOf(project))?.total).toBe(5);
    });

    it("should leave out the metrics of the Core, but not a folder in a project", () => {
      const metrics = uuid.create();
      const inProject = uuid.create();
      const root = Sources.build(
        [make(1, { group: metrics }), make(2, { project: ENGINE, group: inProject })],
        [
          { key: metrics, name: "Metrics", scope: "channel" },
          {
            key: inProject,
            name: "Metrics",
            scope: "channel",
            parent: { type: "project", key: ENGINE },
          },
        ],
        PROJECTS,
      );
      expect(root.branches.map(({ name }) => name)).toEqual(["Engine tests"]);
      expect(Sources.toLines(root, []).get(Sources.keyOf())?.total).toBe(1);
    });
  });

  describe("isMadeHere", () => {
    it.each<[string, boolean, Overrides]>([
      ["a channel of its own", true, {}],
      ["a copy from another Core", false, { origin: { core: OTHER, channel: 9 } }],
      ["a channel that came back", true, { origin: { core: HERE, channel: 9 } }],
    ])("should tell for %s: %s", (_, expected, overrides) => {
      expect(Sources.isMadeHere(make(1, overrides), HERE)).toBe(expected);
    });
  });

  describe("the nearest choice", () => {
    it("should copy nothing without a choice", () => {
      expect(lineOf([])).toMatchObject({ choice: "none", isOwn: false, copied: 0 });
    });

    it("should give the choice of the Core to every line", () => {
      const sources = [source(undefined, { every: 10 })];
      expect(lineOf(sources)).toMatchObject({ choice: 10, isOwn: true, copied: 7 });
      [project, folder(NOISY), channelItem(7)].forEach((item) =>
        expect(lineOf(sources, item)).toMatchObject({ choice: 10, isOwn: false }),
      );
    });

    it("should take the choice of a channel before that of its folder", () => {
      const sources = [
        source(folder(HOTFIRE), { excluded: true }),
        source(channelItem(1), { every: 5 }),
      ];
      expect(lineOf(sources, channelItem(1))).toMatchObject({ choice: 5, isOwn: true });
      expect(lineOf(sources, channelItem(2)).choice).toBe("none");
    });

    it("should take the nearest folder before the folder above it", () => {
      const sources = [
        source(folder(HOTFIRE), { every: 10 }),
        source(folder(NOISY), { excluded: true }),
      ];
      expect(lineOf(sources, channelItem(3)).choice).toBe("none");
      expect(lineOf(sources, channelItem(1)).choice).toBe(10);
    });

    it("should take a folder before its project, and a project before the Core", () => {
      const sources = [
        source(undefined),
        source(project, { every: 100 }),
        source(folder(VIBRATION), { every: 10 }),
      ];
      expect(lineOf(sources, channelItem(4)).choice).toBe(10);
      expect(lineOf(sources, channelItem(5)).choice).toBe(100);
      expect(lineOf(sources, channelItem(6)).choice).toBe(1);
    });

    it("should not depend on the order of the sources", () => {
      const sources = [
        source(folder(NOISY), { excluded: true }),
        source(project, { every: 100 }),
        source(undefined),
      ];
      const choices = (list: link.copy.Source[]) =>
        [...Sources.toLines(ROOT, list)].map(([key, { choice }]) => [key, choice]);
      expect(choices(sources)).toEqual(choices(sources.toReversed()));
    });
  });

  describe("setChoice", () => {
    it("should add a choice for the line of a folder", () => {
      const key = Sources.keyOf(folder(NOISY));
      expect(Sources.setChoice([source(undefined)], key, "none")).toEqual([
        source(undefined),
        source(folder(NOISY), { excluded: true }),
      ]);
    });

    it("should replace the choice of a line in its place", () => {
      const sources = [source(project, { excluded: true }), source(channelItem(1))];
      expect(Sources.setChoice(sources, Sources.keyOf(project), 10)).toEqual([
        source(project, { every: 10 }),
        source(channelItem(1)),
      ]);
    });

    it("should hold no item for the whole Core", () => {
      const [first] = Sources.setChoice([], Sources.CORE, 1);
      expect(first).toEqual({ every: 1, excluded: false });
    });

    it("should let a line follow the one above again", () => {
      const sources = [source(undefined), source(channelItem(1), { every: 10 })];
      expect(Sources.setChoice(sources, Sources.keyOf(channelItem(1)), null)).toEqual([
        source(undefined),
      ]);
    });
  });

  describe("unlistedOf", () => {
    it("should find the choice of a folder that is gone", () => {
      const gone = source(folder(uuid.create()), { every: 10 });
      const sources = [source(undefined), gone];
      const lines = Sources.toLines(ROOT, sources);
      expect(Sources.unlistedOf(lines, sources)).toEqual([gone]);
    });
  });

  describe("summarize", () => {
    it.each<[string, link.copy.Source[]]>([
      ["0 of 7 channels", []],
      ["7 channels", [source(undefined)]],
      ["7 channels at 1 of 10", [source(undefined, { every: 10 })]],
      [
        "6 of 7 channels, 3 of them at 1 of 10",
        [
          source(undefined),
          source(folder(HOTFIRE), { every: 10 }),
          source(folder(VIBRATION), { excluded: true }),
          source(channelItem(3), { every: 10 }),
        ],
      ],
      [
        "7 channels, 2 of them with fewer samples",
        [
          source(undefined),
          source(channelItem(1), { every: 10 }),
          source(channelItem(2), { every: 100 }),
        ],
      ],
    ])("should say %s", (expected, sources) => {
      expect(Sources.summarize(lineOf(sources))).toEqual(expected);
    });
  });
});
