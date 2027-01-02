// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { retention } from "@/retention";

const FOLDER = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const LABEL = "0b6e2c4a-1d3f-4e5a-9b7c-8d6e5f4a3b2c";

const createRule = (): retention.Rule =>
  retention.ruleZ.parse({
    target: group.resourceID(FOLDER),
    keep: TimeSpan.days(30),
    keepLonger: [{ keep: TimeSpan.days(365) }],
  });

describe("retention.reduceAll", () => {
  it("should set the base time, and return an inverse that restores the rule", () => {
    const prev = createRule();
    const { next, inverse } = retention.reduceAll(prev, [
      retention.set({ path: ["keep"], value: Number(TimeSpan.days(7).valueOf()) }),
    ]);
    expect(next.keep).toEqual(TimeSpan.days(7));
    expect(retention.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should remove the base time, so that the rule keeps data forever", () => {
    const { next } = retention.reduceAll(createRule(), [
      retention.remove({ key: "keep" }),
    ]);
    expect(next.keep).toBeUndefined();
  });

  it("should set the list of data to keep longer from its cached form", () => {
    const prev = createRule();
    const action = retention.encode(
      prev,
      retention.set({ path: ["keepLonger"], value: [{ label: LABEL }] }),
    );
    expect(action).toMatchObject({ set: { path: ["keep_longer"] } });
    const { next } = retention.reduceAll(prev, [action]);
    expect(next.keepLonger).toEqual([{ label: LABEL }]);
  });

  it("should hold a time that is too short, which the Core refuses", () => {
    const { next } = retention.reduceAll(createRule(), [
      retention.set({ path: ["keep"], value: 1 }),
    ]);
    expect(next.keep).toEqual(new TimeSpan(1));
  });

  it("should throw for a path outside the times of the rule", () => {
    expect(() =>
      retention.reduceAll(createRule(), [
        retention.set({ path: ["target"], value: group.resourceID(LABEL) }),
      ]),
    ).toThrow('no editable field at "target"');
  });

  it("should take the rule that a create carries", () => {
    const rule = createRule();
    const action = retention.create({ rule });
    expect(retention.reduceAll(createRule(), [action]).next).toEqual(rule);
    expect(retention.createOf(action)).toEqual(rule);
    expect(retention.createOf(retention.remove({ key: "keep" }))).toBeUndefined();
  });
});
