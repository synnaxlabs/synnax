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

import { Viewport } from "@/viewport";
import { Diagram } from "@/vis/diagram";

// Each gesture as its name and its bindings, such as "Pan: Shift+Drag, Middle drag".
const print = (gestures: Viewport.GestureDescription[]): string[] =>
  gestures.map(
    ({ name, bindings }) => `${name}: ${bindings.map(Shortcut.format).join(", ")}`,
  );

const describeIn = (mode: Viewport.Mode, editable: boolean): string[] =>
  print(
    Diagram.describeGestures({ gestures: Viewport.DEFAULT_GESTURES[mode], editable }),
  );

describe("Diagram.describeGestures", () => {
  it("should select an area on a drag in select mode", () => {
    expect(describeIn("select", true)).toEqual([
      "Select an area: Drag",
      "Add to or remove from the selection: Shift+Click",
      "Pan: Shift+Drag",
      "Zoom: Scroll",
      "Fit to view: Mod+Click",
    ]);
  });

  it("should pan on a drag in pan mode", () => {
    expect(describeIn("pan", true)).toEqual([
      "Select an area: Alt+Drag",
      "Add to or remove from the selection: Shift+Click",
      "Pan: Drag, Middle drag",
      "Zoom: Scroll",
      "Fit to view: Mod+Click",
    ]);
  });

  it("should list no selection when no one can edit the diagram", () => {
    for (const mode of ["select", "pan"] as const)
      expect(describeIn(mode, false)).toEqual([
        "Pan: Shift+Drag",
        "Zoom: Scroll",
        "Fit to view: Mod+Click",
      ]);
  });
});
