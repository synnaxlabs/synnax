// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { describe, expect, it } from "vitest";

import { toText } from "@/components/keys/text";

describe("toText", () => {
  it("should name the keys of both platforms when they differ", () => {
    expect(toText("Mod+Shift+P")).toBe("Ctrl+Shift+P (Cmd+Shift+P on macOS)");
    expect(toText("Alt+B")).toBe("Alt+B (Option+B on macOS)");
  });

  it("should print keys that are the same on each platform once", () => {
    expect(toText("Control+C")).toBe("Ctrl+C");
    expect(toText("Shift+1")).toBe("Shift+1");
  });

  it("should print the words of named keys", () => {
    expect(toText("Enter")).toBe("Enter");
    expect(toText("Escape")).toBe("Esc");
    expect(toText("PageUp")).toBe("Page Up");
    expect(toText("Shift+Plus")).toBe("Shift++");
  });

  it("should join the chords of a sequence", () => {
    expect(toText("G G")).toBe("G then G");
  });

  it("should capitalize a letter", () => {
    expect(toText("Mod+k")).toBe("Ctrl+K (Cmd+K on macOS)");
  });

  it("should print the modifiers in one order", () => {
    expect(toText("Shift+Mod+P")).toBe("Ctrl+Shift+P (Cmd+Shift+P on macOS)");
  });

  it("should print Ctrl once when Mod and Control are the same key", () => {
    expect(toText("Mod+Control+K")).toBe("Ctrl+K (Cmd+Ctrl+K on macOS)");
  });

  it("should ignore repeated spaces in a sequence", () => {
    expect(toText("G  G")).toBe("G then G");
  });

  it.each(["Mod+k", "Shift+Mod+P", "Mod+Control+K", "G  G", "Shift+Alt+PageUp"])(
    "should read %s as the keycap does",
    (keys) => {
      expect(toText(keys)).toBe(toText(Shortcut.format(Shortcut.parse(keys))));
    },
  );
});
