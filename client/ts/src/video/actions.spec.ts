// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { video } from "@/video";

const G1 = "11111111-1111-4111-8111-111111111111";
const G2 = "22222222-2222-4222-8222-222222222222";

const createView = (overrides: Partial<video.Video> = {}): video.Video => ({
  key: uuid.create(),
  handle: "test_stand",
  name: "Test Stand",
  ...overrides,
});

describe("video reducer", () => {
  it.each([
    { field: "name", before: "Test Stand", after: "Pad" },
    { field: "channel", before: 1, after: 2 },
    { field: "range", before: G1, after: G2 },
    { field: "group", before: G1, after: G2 },
    { field: "project", before: G1, after: G2 },
  ] as const)("should set the $field and undo it", ({ field, before, after }) => {
    const doc = createView({ [field]: before });
    const { next, inverse, targets } = video.reduceAll(doc, [
      video.set({ path: [field], value: after }),
    ]);
    expect(next).toEqual({ ...doc, [field]: after });
    expect(targets).toEqual([field]);
    expect(video.reduceAll(next, inverse).next).toEqual(doc);
  });

  it.each([
    { field: "channel", value: 1 },
    { field: "range", value: G1 },
    { field: "group", value: G1 },
    { field: "project", value: G1 },
  ] as const)("should clear the $field and undo it", ({ field, value }) => {
    const doc = createView({ [field]: value });
    const removed = video.reduceAll(doc, [video.remove({ key: field })]);
    expect(removed.next).not.toHaveProperty(field);
    expect(video.reduceAll(removed.next, removed.inverse).next).toEqual(doc);
    const { next } = video.reduceAll(doc, [video.set({ path: [field], value: null })]);
    expect(next).not.toHaveProperty(field);
  });

  it("should refuse a set of the key", () => {
    expect(() =>
      video.reduceAll(createView(), [video.set({ path: ["key"], value: G1 })]),
    ).toThrow('no editable field at "key"');
  });

  it("should replace the whole view on a create", () => {
    const doc = createView({ channel: 1 });
    const created = createView({ key: doc.key, name: "Created" });
    expect(video.reduceAll(doc, [video.create({ video: created })]).next).toEqual(
      created,
    );
  });
});
