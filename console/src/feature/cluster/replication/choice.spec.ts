// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import {
  type Choice,
  marksOf,
  NOTHING,
  tick,
  widen,
} from "@/feature/cluster/replication/choice";
import { type Item, mergeTrees, type Shared } from "@/feature/cluster/replication/tree";

const folder = (key: string, ...items: Item[]): Item => ({
  key: `group:${key}`,
  id: { type: "group", key },
  name: key,
  items,
});
const channel = (key: string): Item => ({
  key: `channel:${key}`,
  id: { type: "channel", key },
  name: key,
  items: [],
});
const group = (key: string): resource.ID => ({ type: "group", key });

const some = (targets: resource.ID[], except: resource.ID[] = []): Choice => ({
  everything: false,
  targets,
  except,
});
const ALL: Choice = { everything: true, targets: [], except: [] };

/** pumps(1 2 inner(3 4)) tanks(5 6) */
const TREE = [
  folder(
    "pumps",
    channel("1"),
    channel("2"),
    folder("inner", channel("3"), channel("4")),
  ),
  folder("tanks", channel("5"), channel("6")),
];

/** @returns the keys of the channels that one Core with the choice copies. */
const keysIn = (choice: Choice, tree: Item[] = TREE): string[] => {
  const lines = mergeTrees(new Map([["core", tree]]));
  const { ticked } = marksOf(lines, new Map([["core", choice]]));
  const keys: string[] = [];
  const visit = ({ key, on, items }: Shared): void => {
    if (ticked.has(key)) on.forEach(({ id }) => keys.push(id.key));
    items.forEach(visit);
  };
  lines.forEach(visit);
  return keys.toSorted();
};

describe("what a choice copies", () => {
  it("should let the nearest entry above a channel decide", () => {
    const choice = some(
      [group("pumps"), { type: "channel", key: "3" }],
      [group("inner")],
    );
    expect(keysIn(choice)).toEqual(["1", "2", "3"]);
  });
  it("should take the whole Core without the exceptions", () => {
    expect(keysIn({ ...ALL, except: [group("tanks")] })).toEqual(["1", "2", "3", "4"]);
  });
  it("should take nothing for a choice whose last target is gone", () => {
    expect(keysIn(some([]))).toEqual([]);
  });
});

const id = (key: string): resource.ID =>
  /^\d+$/.test(key) ? { type: "channel", key } : group(key);
const on = (choice: Choice, ...keys: string[]): Choice =>
  tick(TREE, choice, keys.map(id), true);
const off = (choice: Choice, ...keys: string[]): Choice =>
  tick(TREE, choice, keys.map(id), false);

describe("tick", () => {
  it("should name a folder that a person ticks, so that later channels follow", () => {
    expect(on(NOTHING, "tanks")).toEqual(some([id("tanks")]));
  });

  it("should name the channels when each one of a folder is ticked", () => {
    const choice = on(on(NOTHING, "5"), "6");
    expect(choice).toEqual(some([id("5"), id("6")]));
    const later = [folder("tanks", channel("5"), channel("6"), channel("7"))];
    expect(keysIn(choice, later)).toEqual(["5", "6"]);
  });

  it("should name the folder on a click after its channels", () => {
    expect(on(on(NOTHING, "5", "6"), "tanks")).toEqual(some([id("tanks")]));
  });

  it("should leave out a channel, and a folder inside", () => {
    const choice = off(on(NOTHING, "pumps"), "2", "inner");
    expect(choice).toEqual(some([id("pumps")], [id("2"), id("inner")]));
  });

  it("should give the same choice back after a click is undone", () => {
    const start = on(NOTHING, "pumps");
    expect(on(off(start, "2"), "2")).toEqual(start);
  });

  it("should drop a folder whose channels were all unticked one by one", () => {
    expect(off(off(on(NOTHING, "tanks"), "5"), "6")).toEqual(NOTHING);
    const inside = some([id("pumps"), id("inner")]);
    expect(off(off(inside, "3"), "4")).toEqual(some([id("pumps")], [id("inner")]));
  });

  it("should never stay at the whole Core when nothing is ticked", () => {
    expect(off(ALL, "pumps", "tanks")).toEqual(NOTHING);
    expect(off(ALL, "1", "2", "3", "4", "5", "6")).toEqual(NOTHING);
  });

  it("should keep the whole Core when a part is left out", () => {
    expect(off(ALL, "tanks")).toEqual({ ...ALL, except: [id("tanks")] });
  });

  it("should take one channel of a folder that the whole Core leaves out", () => {
    expect(on(off(ALL, "inner"), "3")).toEqual({
      everything: true,
      targets: [id("3")],
      except: [id("inner")],
    });
  });

  it("should keep entries that nobody touched, also ones that change nothing", () => {
    const choice = on(some([id("pumps"), id("inner")]), "5");
    expect(choice).toEqual(some([id("pumps"), id("inner"), id("5")]));
  });

  it("should keep entries that the tree does not hold", () => {
    const choice = off(some([id("pumps"), id("away")], [id("gone")]), "1");
    expect(choice).toEqual(some([id("away"), id("pumps")], [id("gone"), id("1")]));
  });

  it("should keep a folder that has no channel yet", () => {
    const tree = [...TREE, folder("empty")];
    const choice = tick(tree, NOTHING, [id("empty")], true);
    expect(tick(tree, choice, [id("1")], true)).toEqual(some([id("1"), id("empty")]));
  });

  it("should copy exactly what is ticked after any two clicks", () => {
    const lines = ["pumps", "inner", "tanks", "1", "2", "3", "4", "5", "6"];
    const within = (key: string): string[] =>
      keysIn(key === "" ? NOTHING : on(NOTHING, key));
    const starts = [NOTHING, ALL, on(NOTHING, "pumps"), off(ALL, "inner")];
    for (const start of starts)
      for (const first of lines)
        for (const second of lines)
          for (const isOn of [true, false]) {
            const expected = new Set([...keysIn(start), ...within(first)]);
            within(second).forEach((key) =>
              isOn ? expected.add(key) : expected.delete(key),
            );
            const choice = tick(TREE, on(start, first), [id(second)], isOn);
            expect(keysIn(choice)).toEqual([...expected].toSorted());
          }
  });
});

describe("widen", () => {
  const trees = new Map([
    ["a", TREE],
    ["b", [folder("tanks", channel("5"))]],
  ]);
  const widened = (a: Choice, b: Choice): Choice[] => [
    ...widen(
      trees,
      new Map([
        ["a", a],
        ["b", b],
      ]),
    ).values(),
  ];

  it("should take everything when each folder of each Core is ticked", () => {
    const all = on(NOTHING, "pumps", "tanks");
    expect(widened(all, on(NOTHING, "tanks"))).toEqual([ALL, ALL]);
  });

  it("should keep what is left out of a ticked folder as an exception", () => {
    const part = on(off(on(NOTHING, "pumps"), "inner"), "3", "tanks");
    expect(widened(part, ALL)).toEqual([
      { everything: true, targets: [id("3")], except: [id("inner")] },
      ALL,
    ]);
  });

  it("should keep a Core whose only folder is ticked when another Core has more", () => {
    const tanks = on(NOTHING, "tanks");
    expect(widened(tanks, tanks)).toEqual([tanks, tanks]);
  });

  it("should not take later channels for channels that were ticked one by one", () => {
    const loose = new Map([["a", [channel("1"), channel("2")]]]);
    const choices = new Map([["a", some([id("1"), id("2")])]]);
    expect(widen(loose, choices)).toEqual(choices);
  });

  it("should not wait for a folder that has no channel to tick", () => {
    const tree = new Map([["a", [...TREE, folder("empty")]]]);
    const choices = new Map([["a", on(NOTHING, "pumps", "tanks")]]);
    expect(widen(tree, choices)).toEqual(new Map([["a", ALL]]));
  });
});

describe("marksOf", () => {
  const marks = (...choices: Choice[]) => {
    const trees = new Map(choices.map((_, i) => [`core ${i}`, TREE]));
    const lines = mergeTrees(trees);
    const names = new Map<string, string>();
    const learn = ({ key, name, items }: Shared): void => {
      names.set(key, name);
      items.forEach(learn);
    };
    lines.forEach(learn);
    const all = new Map(choices.map((choice, i) => [`core ${i}`, choice]));
    const { ticked, partial } = marksOf(lines, all);
    const draw = (keys: ReadonlySet<string>): string =>
      [...keys].map((key) => names.get(key)).join(" ");
    return { ticked: draw(ticked), partial: draw(partial) };
  };

  it("should tell a named folder from one whose channels are all ticked", () => {
    expect(marks(on(NOTHING, "tanks"))).toEqual({ ticked: "5 6", partial: "" });
    expect(marks(on(NOTHING, "5", "6"))).toEqual({ ticked: "5 6", partial: "tanks" });
  });

  it("should mark a channel that only one of two Cores copies", () => {
    expect(marks(on(NOTHING, "5"), NOTHING)).toEqual({ ticked: "", partial: "5" });
  });

  it("should mark a folder that only one of two Cores names", () => {
    expect(marks(on(NOTHING, "tanks"), on(NOTHING, "5", "6"))).toEqual({
      ticked: "5 6",
      partial: "tanks",
    });
  });
});
