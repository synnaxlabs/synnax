// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { cleanup } from "@/cleanup";
import { group } from "@/group";

const FOLDER = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const LABEL = "0b6e2c4a-1d3f-4e5a-9b7c-8d6e5f4a3b2c";

const createRule = (): cleanup.Rule =>
  cleanup.ruleZ.parse({
    target: group.resourceID(FOLDER),
    keep: TimeSpan.days(30),
    keepLonger: [{ keep: TimeSpan.days(365) }],
    starts: new TimeStamp(5),
  });

describe("cleanup.reduceAll", () => {
  it("should set the base time, and return an inverse that restores the rule", () => {
    const prev = createRule();
    const { next, inverse } = cleanup.reduceAll(prev, [
      cleanup.set({ path: ["keep"], value: Number(TimeSpan.days(7).valueOf()) }),
    ]);
    expect(next.keep).toEqual(TimeSpan.days(7));
    expect(cleanup.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should remove the base time, so that the rule keeps data forever", () => {
    const { next } = cleanup.reduceAll(createRule(), [cleanup.remove({ key: "keep" })]);
    expect(next.keep).toBeUndefined();
  });

  it("should set the list of data to keep longer from its cached form", () => {
    const prev = createRule();
    const action = cleanup.encode(
      prev,
      cleanup.set({ path: ["keepLonger"], value: [{ label: LABEL }] }),
    );
    expect(action).toMatchObject({ set: { path: ["keep_longer"] } });
    const { next } = cleanup.reduceAll(prev, [action]);
    expect(next.keepLonger).toEqual([{ label: LABEL }]);
  });

  it("should take the start that the Core sends, with no inverse", () => {
    const starts = new TimeStamp(12);
    const action = cleanup.startsChanged({ starts });
    const { next, inverse } = cleanup.reduceAll(createRule(), [action]);
    expect(next.starts).toEqual(starts);
    expect(inverse).toEqual([]);
    expect(cleanup.encode(createRule(), action)).toBe(action);
  });

  it("should hold a time that is too short, which the Core refuses", () => {
    const { next } = cleanup.reduceAll(createRule(), [
      cleanup.set({ path: ["keep"], value: 1 }),
    ]);
    expect(next.keep).toEqual(new TimeSpan(1));
  });

  it("should throw for a path outside the times of the rule", () => {
    expect(() =>
      cleanup.reduceAll(createRule(), [
        cleanup.set({ path: ["target"], value: group.resourceID(LABEL) }),
      ]),
    ).toThrow('no editable field at "target"');
  });

  it("should take the rule that a create carries", () => {
    const rule = createRule();
    const action = cleanup.create({ rule });
    expect(cleanup.reduceAll(createRule(), [action]).next).toEqual(rule);
    expect(cleanup.createOf(action)).toEqual(rule);
    expect(cleanup.createOf(cleanup.remove({ key: "keep" }))).toBeUndefined();
  });
});
