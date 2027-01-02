// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Rate, TimeStamp, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { group } from "@/group";
import { replication } from "@/replication";

const { policy } = replication;
const CORE = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const FOLDER = group.resourceID("0b6e2c4a-1d3f-4e5a-9b7c-8d6e5f4a3b2c");
const PART = group.resourceID("7c1d2e3f-4a5b-4c6d-9e8f-1a2b3c4d5e6f");

const createPolicy = (): replication.policy.Policy =>
  policy.policyZ.parse({ cores: [{ core: CORE, targets: [FOLDER] }] });

describe("policy.reduceAll", () => {
  it.each([
    ["samples", { type: "reduced", rate: new Rate(10), aggregation: "average" }],
    ["every", true],
    ["cores", [{ core: CORE, everything: true, targets: [], except: [PART] }]],
  ])(
    "should set %s, and return an inverse that restores the policy",
    (field, value) => {
      const prev = createPolicy();
      const { next, inverse } = policy.reduceAll(prev, [
        policy.set({ path: [field], value }),
      ]);
      expect(next).toEqual({ ...prev, [field]: value });
      expect(policy.reduceAll(next, inverse).next).toEqual(prev);
    },
  );

  it.each([
    ["key", uuid.create()],
    ["saved", 5],
  ])("should refuse a set of %s", (field, value) => {
    expect(() =>
      policy.reduceAll(createPolicy(), [policy.set({ path: [field], value })]),
    ).toThrow(`no editable field at "${field}"`);
  });

  it("should take the time of the save, which nothing undoes", () => {
    const prev = createPolicy();
    const saved = TimeStamp.seconds(5);
    const { next, inverse } = policy.reduceAll(prev, [policy.saved({ saved })]);
    expect(next).toEqual({ ...prev, saved });
    expect(inverse).toEqual([]);
  });

  it("should take the policy that a create carries", () => {
    const made = { ...createPolicy(), every: true };
    const create = policy.create({ policy: made });
    expect(policy.reduceAll(createPolicy(), [create]).next).toEqual(made);
    expect(policy.createOf(create)).toEqual(made);
  });
});

describe("policy.encode", () => {
  it("should send an edit that gives the same policy when the Core applies it", () => {
    const prev = createPolicy();
    const samples = {
      type: "reduced",
      rate: new Rate(10),
      aggregation: "average",
    } as const;
    const action = policy.encode(
      prev,
      policy.set({ path: ["samples"], value: samples }),
    );
    expect(policy.reduceAll(prev, [action]).next.samples).toEqual(samples);
  });

  it.each([
    ["create", () => policy.create({ policy: createPolicy() })],
    ["saved", () => policy.saved({ saved: TimeStamp.seconds(5) })],
  ])("should leave a %s as it is", (_, make) => {
    const action = make();
    expect(policy.encode(createPolicy(), action)).toBe(action);
  });
});
