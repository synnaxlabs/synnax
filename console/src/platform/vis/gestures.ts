// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Viewport } from "@synnaxlabs/pluto";

import type { Panel } from "@/platform/panel";

const DRAGS: Record<Viewport.MouseButton, string> = {
  left: "Drag",
  middle: "Middle drag",
  right: "Right drag",
};

const bindingOf = (key: string, modifier?: Viewport.Modifier): Shortcut.Binding => [
  {
    key,
    mod: modifier === "Mod",
    control: false,
    alt: modifier === "Alt",
    shift: modifier === "Shift",
  },
];

const dragOf = ({ button, modifier }: Viewport.Gesture): Shortcut.Binding =>
  bindingOf(DRAGS[button], modifier);

const ZOOM: Panel.Gesture = {
  key: "zoom",
  name: "Zoom",
  bindings: [bindingOf("Scroll")],
};

/** @returns the mouse gestures of a plot whose viewport is in the mode. */
export const createPlotGestures = (mode: Viewport.Mode): Panel.Gesture[] => {
  const { zoom, pan, select, zoomReset } = Viewport.DEFAULT_GESTURES[mode];
  return [
    { key: "zoom-area", name: "Zoom to an area", bindings: zoom.map(dragOf) },
    { key: "pan", name: "Pan", bindings: pan.map(dragOf) },
    { key: "select", name: "Select a span", bindings: select.map(dragOf) },
    {
      key: "reset",
      name: "Reset the zoom",
      bindings: zoomReset.map(Viewport.bindingOf),
    },
    ZOOM,
    { key: "zoom-x", name: "Zoom along X", bindings: [bindingOf("Scroll", "Alt")] },
    { key: "zoom-y", name: "Zoom along Y", bindings: [bindingOf("Scroll", "Mod")] },
  ];
};

export interface CreateDiagramGesturesParams {
  mode: Viewport.Mode;
  /** Whether a person can edit the diagram now. */
  editable: boolean;
}

// React Flow starts a mode with a key held when a gesture of the mode holds one, and
// then ignores the other gestures of the mode.
const modifierOf = (gestures: Viewport.Gesture[]): Viewport.Modifier | undefined =>
  gestures.find((g) => g.modifier != null)?.modifier;

/** @returns the mouse gestures of a diagram, such as a schematic, in the mode. */
export const createDiagramGestures = ({
  mode,
  editable,
}: CreateDiagramGesturesParams): Panel.Gesture[] => {
  const { pan, select, zoomReset } = Viewport.DEFAULT_GESTURES[mode];
  const fit: Panel.Gesture = {
    key: "fit",
    name: "Fit to view",
    bindings: zoomReset.map(Viewport.bindingOf),
  };
  // A diagram that no one can edit selects nothing, and pans on Shift in each mode.
  if (!editable)
    return [
      { key: "pan", name: "Pan", bindings: [bindingOf("Drag", "Shift")] },
      ZOOM,
      fit,
    ];
  const panKey = modifierOf(pan);
  return [
    {
      key: "select",
      name: "Select an area",
      bindings: [bindingOf("Drag", modifierOf(select))],
    },
    {
      key: "multi",
      name: "Add to or remove from the selection",
      bindings: [bindingOf("Click", "Shift")],
    },
    {
      key: "pan",
      name: "Pan",
      bindings:
        panKey == null
          ? [bindingOf("Drag"), bindingOf("Middle drag")]
          : [bindingOf("Drag", panKey)],
    },
    ZOOM,
    fit,
  ];
};
