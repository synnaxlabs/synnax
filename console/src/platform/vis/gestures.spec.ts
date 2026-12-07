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

import type { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";

// Each gesture as its name and its bindings, such as "Pan: Shift+Drag, Middle drag".
const print = (gestures: Panel.Gesture[]): string[] =>
  gestures.map(
    ({ name, bindings }) => `${name}: ${bindings.map(Shortcut.format).join(", ")}`,
  );

describe("Vis.createPlotGestures", () => {
  it("should zoom to an area on a drag in zoom mode", () => {
    expect(print(Vis.createPlotGestures("zoom"))).toEqual([
      "Zoom to an area: Drag",
      "Pan: Shift+Drag, Middle drag",
      "Select a span: Alt+Drag, Right drag",
      "Reset the zoom: Mod+Click",
      "Zoom: Scroll",
      "Zoom along X: Alt+Scroll",
      "Zoom along Y: Mod+Scroll",
    ]);
  });

  it("should select a span on a drag in select mode", () => {
    expect(print(Vis.createPlotGestures("select")).slice(0, 3)).toEqual([
      "Zoom to an area: Alt+Drag",
      "Pan: Shift+Drag, Middle drag",
      "Select a span: Drag",
    ]);
  });
});

describe("Vis.createDiagramGestures", () => {
  it("should select an area on a drag in select mode", () => {
    expect(
      print(Vis.createDiagramGestures({ mode: "select", editable: true })),
    ).toEqual([
      "Select an area: Drag",
      "Add to or remove from the selection: Shift+Click",
      "Pan: Shift+Drag",
      "Zoom: Scroll",
      "Fit to view: Mod+Click",
    ]);
  });

  it("should pan on a drag in pan mode", () => {
    expect(print(Vis.createDiagramGestures({ mode: "pan", editable: true }))).toEqual([
      "Select an area: Alt+Drag",
      "Add to or remove from the selection: Shift+Click",
      "Pan: Drag, Middle drag",
      "Zoom: Scroll",
      "Fit to view: Mod+Click",
    ]);
  });

  it("should list no selection when no one can edit the diagram", () => {
    for (const mode of ["select", "pan"] as const)
      expect(print(Vis.createDiagramGestures({ mode, editable: false }))).toEqual([
        "Pan: Shift+Drag",
        "Zoom: Scroll",
        "Fit to view: Mod+Click",
      ]);
  });
});
