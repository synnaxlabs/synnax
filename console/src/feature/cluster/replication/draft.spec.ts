// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, type resource } from "@synnaxlabs/client";
import { TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { type Choice, NOTHING } from "@/feature/cluster/replication/choice";
import {
  awayText,
  choicesOf,
  createDraft,
  draftOf,
  EVERYTHING,
  goneFrom,
  laterText,
  refusalText,
  sendersOf,
  storedOf,
  storeRefusalText,
  without,
} from "@/feature/cluster/replication/draft";
import { type Item, mergeTrees } from "@/feature/cluster/replication/tree";

const PUMPS = uuid.create();
const TANKS = uuid.create();
const OFFICE = uuid.create();

const createFolder = (name: string, items: Item[] = []): Item => {
  const key = uuid.create();
  return { id: { type: "group", key }, key: `group:${key}`, name, items };
};

const only = (...targets: resource.ID[]): Choice => ({
  everything: false,
  targets,
  except: [],
});

const allBut = (...except: resource.ID[]): Choice => ({
  everything: true,
  targets: [],
  except,
});

describe("storedOf", () => {
  it("should store every Core when each one sends everything", () => {
    const choices = new Map([
      [PUMPS, EVERYTHING],
      [TANKS, EVERYTHING],
    ]);
    expect(storedOf(choices, true, OFFICE)).toEqual({ every: true, cores: [] });
  });

  it("should name a Core only for its exception when every Core sends", () => {
    const valves = createFolder("Valves").id;
    const choices = new Map([
      [PUMPS, allBut(valves)],
      [TANKS, EVERYTHING],
    ]);
    const stored = storedOf(choices, true, OFFICE);
    expect(stored).toEqual({
      every: true,
      cores: [{ core: PUMPS, everything: true, targets: [], except: [valves] }],
    });
    expect(laterText(stored, true)).toBe("Cores linked later send everything.");
  });

  it("should name the Cores when all of one Core is left out", () => {
    const choices = new Map([
      [PUMPS, NOTHING],
      [TANKS, EVERYTHING],
    ]);
    const stored = storedOf(choices, true, OFFICE);
    expect(stored.every).toBe(false);
    expect(stored.cores.map(({ core }) => core)).toEqual([TANKS]);
    expect(laterText(stored, true)).toBe(
      "Cores linked later are not part of this policy.",
    );
  });

  it("should name the Cores when only folders are chosen", () => {
    const valves = createFolder("Valves").id;
    const stored = storedOf(new Map([[PUMPS, only(valves)]]), true, OFFICE);
    expect(stored).toEqual({ every: false, cores: [{ core: PUMPS, ...only(valves) }] });
  });

  it("should never let a Core send to itself", () => {
    const choices = new Map([
      [PUMPS, EVERYTHING],
      [OFFICE, EVERYTHING],
    ]);
    const { cores } = storedOf(choices, false, OFFICE);
    expect(cores.map(({ core }) => core)).toEqual([PUMPS]);
  });
});

describe("choicesOf", () => {
  const first = createFolder("Valves");
  const second = createFolder("Valves");
  const lines = mergeTrees(
    new Map([
      [PUMPS, [first, createFolder("Motors")]],
      [TANKS, [second]],
    ]),
  );

  const choose = (choice: Choice, wasEvery = false) =>
    choicesOf(
      { ...createDraft(OFFICE), choices: new Map([[PUMPS, choice]]) },
      [PUMPS, TANKS],
      lines,
      wasEvery,
    ).get(TANKS);

  it("should give a Core that joins what the others have, with its own keys", () => {
    expect(choose(only(first.id))).toEqual(only(second.id));
  });

  it("should give a Core that joins the exceptions of the others", () => {
    expect(choose(allBut(first.id))).toEqual(allBut(second.id));
  });

  it("should give nothing to a Core that has none of the lines", () => {
    const motors = lines.find(({ name }) => name === "Motors")?.on.get(PUMPS);
    if (motors == null) throw new Error("Motors is missing");
    expect(choose(only(motors.id))).toEqual(NOTHING);
  });

  it("should copy everything from an unnamed Core of a policy for every Core", () => {
    expect(choose(only(first.id), true)).toEqual(EVERYTHING);
  });

  it("should give back to a Core what it had before it was taken out", () => {
    const draft = {
      ...createDraft(OFFICE),
      isEvery: false,
      choices: new Map([
        [PUMPS, EVERYTHING],
        [TANKS, only(second.id)],
      ]),
    };
    expect([...choicesOf(draft, [PUMPS], lines, false).keys()]).toEqual([PUMPS]);
    const again = choicesOf(draft, [PUMPS, TANKS], lines, false);
    expect(again.get(TANKS)).toEqual(only(second.id));
  });
});

describe("sendersOf", () => {
  it("should keep a Core that the policy names when no link leads to it", () => {
    const draft = draftOf(
      {
        key: uuid.create(),
        saved: TimeStamp.now(),
        every: true,
        cores: [{ core: PUMPS, ...EVERYTHING }],
        samples: { type: "all" },
      },
      OFFICE,
    );
    expect(sendersOf(draft, [TANKS])).toEqual([TANKS, PUMPS]);
  });
});

describe("goneFrom", () => {
  const valves = createFolder("Valves");
  const deleted = createFolder("Motors").id;

  it("should find a target deep in the tree and name only the deleted one", () => {
    const choice = only(valves.id, deleted);
    expect(goneFrom(choice, [createFolder("Test", [valves])])).toEqual([deleted]);
  });

  it("should take the deleted ones out of both lists", () => {
    const choice = { ...only(valves.id, deleted), except: [deleted] };
    expect(without(choice, [deleted])).toEqual(only(valves.id));
  });
});

describe("awayText", () => {
  it("should say what a Core that does not answer does", () => {
    expect(awayText(EVERYTHING)).toBe("It sends everything.");
    expect(awayText(NOTHING)).toBe("It is not part of this policy.");
    expect(awayText(only(createFolder("Valves").id))).toBe(
      "It keeps its part of this policy.",
    );
  });
});

describe("refusalText", () => {
  const metrics = createFolder("Metrics");
  const tree = [createFolder("Lab", [createFolder("Valves"), metrics])];
  const choice = only(createFolder("Gone").id, metrics.id);
  const refuse = (path: string): Error =>
    new PathError(path, new Error("the metrics stay here"));

  it("should name the line that a Core refused in place of its position", () => {
    expect(refusalText(refuse("targets.1"), choice, tree)).toBe(
      "Metrics: the metrics stay here",
    );
  });

  it("should give only the reason for a line that the Core does not have", () => {
    expect(refusalText(refuse("targets.0"), choice, tree)).toBe(
      "the metrics stay here",
    );
  });

  it("should keep the text of any other error", () => {
    expect(refusalText(new Error("no answer"), choice, tree)).toBe("no answer");
  });

  it("should name the Core that sends when a policy is refused for it", () => {
    const stored = { every: false, cores: [{ core: PUMPS, ...choice }] };
    const textFor = (path: string): string =>
      storeRefusalText(
        refuse(path),
        stored,
        new Map([[PUMPS, "Pump room"]]),
        new Map([[PUMPS, tree]]),
      );
    expect(textFor("cores.0")).toBe("Pump room: the metrics stay here");
    expect(textFor("cores.0.targets.1")).toBe(
      "Pump room: Metrics: the metrics stay here",
    );
    expect(textFor("every")).toBe("the metrics stay here");
  });
});
