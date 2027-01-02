// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Rate } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { replication } from "@/replication";

const LINK = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const FOLDER = group.resourceID("0b6e2c4a-1d3f-4e5a-9b7c-8d6e5f4a3b2c");
const PART = group.resourceID("7c1d2e3f-4a5b-4c6d-9e8f-1a2b3c4d5e6f");

const createRule = (): replication.Rule =>
  replication.ruleZ.parse({ link: LINK, targets: [FOLDER] });

describe("replication.reduceAll", () => {
  it("should set the samples, and return an inverse that restores the rule", () => {
    const prev = createRule();
    const { next, inverse } = replication.reduceAll(prev, [
      replication.set({
        path: ["samples"],
        value: { type: "reduced", rate: 10, aggregation: "average" },
      }),
    ]);
    expect(next.samples).toEqual({
      type: "reduced",
      rate: new Rate(10),
      aggregation: "average",
    });
    expect(replication.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should set what the rule leaves out", () => {
    const { next } = replication.reduceAll(createRule(), [
      replication.set({ path: ["except"], value: [PART] }),
    ]);
    expect(next.except).toEqual([PART]);
  });

  it.each([
    ["targets", [FOLDER, PART]],
    ["targets", []],
    ["everything", true],
  ])("should set %s to %j, and return its inverse", (field, value) => {
    const prev = createRule();
    const { next, inverse } = replication.reduceAll(prev, [
      replication.set({ path: [field], value }),
    ]);
    expect(next).toEqual({ ...prev, [field]: value });
    expect(replication.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should refuse a set of the link", () => {
    expect(() =>
      replication.reduceAll(createRule(), [
        replication.set({ path: ["link"], value: LINK }),
      ]),
    ).toThrow('no editable field at "link"');
  });

  it("should take the rule that a create carries", () => {
    const rule = { ...createRule(), except: [PART] };
    const create = replication.create({ rule });
    expect(replication.reduceAll(createRule(), [create]).next).toEqual(rule);
    expect(replication.createOf(create)).toEqual(rule);
  });
});

describe("replication.encode", () => {
  it("should send an edit that gives the same rule when the Core applies it", () => {
    const prev = createRule();
    const samples = { type: "reduced", rate: 10, aggregation: "average" } as const;
    const action = replication.encode(
      prev,
      replication.set({ path: ["samples"], value: samples }),
    );
    expect(action).toMatchObject({ set: { path: ["samples"], value: samples } });
    expect(replication.reduceAll(prev, [action]).next.samples).toEqual({
      ...samples,
      rate: new Rate(10),
    });
  });

  it("should leave the rule that a create carries as it is", () => {
    const create = replication.create({ rule: createRule() });
    expect(replication.encode(createRule(), create)).toBe(create);
  });
});
