// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { command } from "@/vis/command/aether";

describe("command.agree", () => {
  it.each([
    ["within 5% of the change", 96, true],
    ["past the value that was asked", 104, true],
    ["at 5% of the change", 95, true],
    ["short of 5% of the change", 94, false],
    ["at the value where the change began", 0, false],
  ])("should say whether a number %s agrees", (_, reported, agrees) => {
    expect(command.agree(100, reported, { from: 0, precision: 2 })).toBe(agrees);
  });

  it("should measure from the change, not from the value that was asked", () => {
    expect(command.agree(1000, 999, { from: 990 })).toBe(false);
    expect(command.agree(1000, 999.6, { from: 990 })).toBe(true);
  });

  it("should measure a change that goes down", () => {
    expect(command.agree(20, 21, { from: 100 })).toBe(true);
    expect(command.agree(20, 30, { from: 100 })).toBe(false);
  });

  it.each([
    ["the change is not known", undefined],
    ["nothing changes", 70],
  ])("should need two numbers that show the same when %s", (_, from) => {
    expect(command.agree(70, 70.04, { from, precision: 1 })).toBe(true);
    expect(command.agree(70, 70.06, { from, precision: 1 })).toBe(false);
    expect(command.agree(70, 70, { from })).toBe(true);
    expect(command.agree(70, 70.001, { from })).toBe(false);
  });

  it("should never agree with a device that reports no number", () => {
    expect(command.agree(70, NaN, { from: 0, precision: 1 })).toBe(false);
  });

  it("should need an entry or a text to be equal", () => {
    expect(command.agree("open", "open")).toBe(true);
    expect(command.agree("open", "Open")).toBe(false);
  });
});

describe("command.showsCheck", () => {
  it("should show for a value that is what was asked", () => {
    expect(command.showsCheck("open", "open", false)).toBe(true);
  });

  it.each([
    ["old", "open", "open", true],
    ["another one", "open", "shut", false],
    ["missing", "open", null, false],
    ["known while what was asked is not", null, "open", false],
    ["missing like what was asked", null, null, false],
  ])("should not show for a value that is %s", (_, asked, reported, stale) => {
    expect(command.showsCheck(asked, reported, stale)).toBe(false);
  });

  it("should show for a number within 5% of the change", () => {
    expect(command.showsCheck(100, 95, false, { from: 0 })).toBe(true);
    expect(command.showsCheck(100, 95, false)).toBe(false);
  });
});

describe("command.approaches", () => {
  it.each([
    ["moved up toward it", 100, 6, 0, true],
    ["moved down toward it", 0, 94, 100, true],
    ["went past it", 100, 130, 0, true],
    ["moved by 5% of the change", 100, 5, 0, false],
    ["moved away from it", 100, -50, 0, false],
    ["did not move", 100, 0, 0, false],
  ])("should say whether a number %s", (_, asked, reported, from, moved) => {
    expect(command.approaches(asked, reported, from)).toBe(moved);
  });

  it("should take any other entry or text as a move", () => {
    expect(command.approaches("open", "opening", "shut")).toBe(true);
    expect(command.approaches("open", "shut", "shut")).toBe(false);
  });
});

describe("command.checkBox", () => {
  it("should start after the value, centered on its middle", () => {
    const b = command.checkBox({ x: 40, y: 20 }, 12);
    expect(box.left(b)).toBe(40 + command.CHECK_GAP);
    expect(box.center(b).y).toBe(20);
    expect(box.width(b)).toBe(12);
  });
});

describe("command.checkColor", () => {
  const t = theme.themeZ.parse(theme.SYNNAX_LIGHT);

  it("should be quieter than the value on the page, and read on a fill", () => {
    expect(command.checkColor(t)).toEqual(t.colors.gray.l8);
    const fill = color.construct("#1a1a1a");
    expect(command.checkColor(t, fill)).toEqual(theme.mutedTextOn(t, fill));
  });
});
