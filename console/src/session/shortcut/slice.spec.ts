// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Shortcut } from "@/session/shortcut";

describe("Shortcut Slice", () => {
  it("should start with no changed keys and single keys on", () => {
    expect(Shortcut.ZERO_SLICE_STATE.keys).toEqual({});
    expect(Shortcut.ZERO_SLICE_STATE.singleKeysDisabled).toBe(false);
  });

  it("should fill in the defaults for stored state with no fields", () => {
    expect(Shortcut.sliceStateZ.parse({ version: 0 })).toEqual(
      Shortcut.ZERO_SLICE_STATE,
    );
  });

  it("should drop the stored change to a command whose keys do not parse", () => {
    const state = Shortcut.sliceStateZ.parse({
      version: 0,
      keys: { a: ["Mod+O", "Mod+NoSuchKey"], b: ["Alt+B"], c: [] },
    });
    expect(state.keys).toEqual({ b: ["Alt+B"], c: [] });
  });

  it("should set the keys of a command", () => {
    const state = Shortcut.reducer(
      Shortcut.ZERO_SLICE_STATE,
      Shortcut.setKeys({ command: "a", keys: ["Mod+O"] }),
    );
    expect(state.keys).toEqual({ a: ["Mod+O"] });
  });

  it("should keep an empty list for a command whose keys were removed", () => {
    const state = Shortcut.reducer(
      Shortcut.ZERO_SLICE_STATE,
      Shortcut.setKeys({ command: "a", keys: [] }),
    );
    expect(state.keys).toEqual({ a: [] });
  });

  it("should reset one command and keep the others", () => {
    let state = Shortcut.reducer(
      Shortcut.ZERO_SLICE_STATE,
      Shortcut.setKeys({ command: "a", keys: ["Mod+O"] }),
    );
    state = Shortcut.reducer(state, Shortcut.setKeys({ command: "b", keys: [] }));
    state = Shortcut.reducer(state, Shortcut.resetKeys("a"));
    expect(state.keys).toEqual({ b: [] });
  });

  it("should reset every command and keep the single-key choice", () => {
    let state = Shortcut.reducer(
      Shortcut.ZERO_SLICE_STATE,
      Shortcut.setKeys({ command: "a", keys: ["Mod+O"] }),
    );
    state = Shortcut.reducer(state, Shortcut.setSingleKeysDisabled(true));
    state = Shortcut.reducer(state, Shortcut.resetAllKeys());
    expect(state.keys).toEqual({});
    expect(state.singleKeysDisabled).toBe(true);
  });
});
