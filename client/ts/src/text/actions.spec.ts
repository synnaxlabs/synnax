// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { text } from "@/text";

const KEY = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const PROJECT = "7c9f5a3e-4b6d-4e8f-8ab1-2c3d4e5f6071";
const NAMED = { type: "named", key: "1b2c3d4e-5f60-4182-9a4b-5c6d7e8f9001" };

const createBanner = (): text.Style =>
  text.styleZ.parse({ key: KEY, name: "Banner", size: 33, weight: 600, color: NAMED });

describe("text.reduceAll", () => {
  it("should set the size and keep the color by identity", () => {
    const prev = createBanner();
    const { next, targets } = text.reduceAll(prev, [
      text.set({ path: ["size"], value: 40 }),
    ]);
    expect(next.size).toBe(40);
    expect(next.color).toBe(prev.color);
    expect(targets).toEqual(["size"]);
  });

  it("should set the weight and the name", () => {
    const { next } = text.reduceAll(createBanner(), [
      text.set({ path: ["weight"], value: 250 }),
      text.set({ path: ["name"], value: "Banner light" }),
    ]);
    expect(next).toMatchObject({ weight: 250, name: "Banner light" });
  });

  it.each([
    ["size", 4],
    ["weight", 0],
    ["name", ""],
  ])("should hold a %s that only the Core refuses", (field, value) => {
    const { next } = text.reduceAll(createBanner(), [
      text.set({ path: [field], value }),
    ]);
    expect(next).toMatchObject({ [field]: value });
  });

  it("should replace a named color with a fixed color", () => {
    const { next } = text.reduceAll(createBanner(), [
      text.set({ path: ["color"], value: { type: "fixed", value: "#ff0000" } }),
    ]);
    expect(next.color).toMatchObject({ type: "fixed" });
  });

  it("should remove the color", () => {
    const { next } = text.reduceAll(createBanner(), [
      text.remove({ path: [], key: "color" }),
    ]);
    expect(next).not.toHaveProperty("color");
  });

  it("should set the project", () => {
    const { next } = text.reduceAll(createBanner(), [
      text.set({ path: ["project"], value: PROJECT }),
    ]);
    expect(next.project).toBe(PROJECT);
  });

  it("should return an inverse that restores the text style", () => {
    const prev = createBanner();
    const { inverse, next } = text.reduceAll(prev, [
      text.set({ path: ["size"], value: 40 }),
      text.remove({ path: [], key: "color" }),
    ]);
    expect(text.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should throw for a set of the key", () => {
    expect(() =>
      text.reduceAll(createBanner(), [text.set({ path: ["key"], value: KEY })]),
    ).toThrow('no editable field at "key"');
  });

  it("should replace the text style with a created one", () => {
    const created = text.styleZ.parse({ key: KEY, name: "New", size: 12, weight: 400 });
    const { next, inverse } = text.reduceAll(createBanner(), [
      text.create({ style: created }),
    ]);
    expect(next).toEqual(created);
    expect(inverse).toEqual([]);
  });
});

describe("text.encode", () => {
  it("should write a set as it is", () => {
    const action = text.set({ path: ["size"], value: 40 });
    expect(text.encode(createBanner(), action)).toEqual(action);
  });
});

describe("text.createOf", () => {
  it("should return the text style of a create", () => {
    const style = createBanner();
    expect(text.createOf(text.create({ style }))).toEqual(style);
  });

  it("should return undefined for a path action", () => {
    expect(text.createOf(text.set({ path: ["size"], value: 40 }))).toBeUndefined();
  });
});
