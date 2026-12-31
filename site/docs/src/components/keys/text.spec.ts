// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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
});
