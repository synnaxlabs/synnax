// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import type { xy } from "@synnaxlabs/x";

import { Viewport } from "@/viewport";
import { diagram } from "@/vis/diagram/aether";
import type { snap } from "@/vis/diagram/snap";
import type { View } from "@/vis/diagram/view";

export interface ContextValue {
  /** The element that holds the diagram, or null before it mounts. */
  container: HTMLElement | null;
  editable: boolean;
  visible: boolean;
  onEditableChange: (v: boolean) => void;
  viewportMode: Viewport.Mode;
  onViewportModeChange: (v: Viewport.Mode) => void;
  gestures: Viewport.Gestures;
  fitViewOnResize: boolean;
  setFitViewOnResize: (v: boolean) => void;
  fitViewOptions: diagram.FitViewOptions;
  /** @returns whether the focus is on the diagram, outside a text field. */
  hasFocus: () => boolean;
  /** @returns the key of the node under the pointer, or null. */
  hoveredNode: () => string | null;
  /** Zooms the diagram. The keys and the menus share it, so a step goes on from the
   * last one. */
  zoom: (command: View.ZoomCommand) => void;
  /** How drags snap, or undefined when the diagram does not snap. */
  snap?: snap.State;
  onSnapChange: (state: snap.State) => void;
  /** Overrides the node position from React Flow when a resize changes a different
   * box than the node's. */
  setResizePosition: (key: string, position: xy.XY | null) => void;
}

export const [Context, useContext] = context.create<ContextValue>({
  defaultValue: {
    container: null,
    editable: true,
    fitViewOnResize: false,
    fitViewOptions: diagram.FIT_VIEW_OPTIONS,
    gestures: Viewport.SELECT_GESTURES,
    hasFocus: () => false,
    hoveredNode: () => null,
    onEditableChange: () => {},
    onSnapChange: () => {},
    onViewportModeChange: () => {},
    setFitViewOnResize: () => {},
    setResizePosition: () => {},
    viewportMode: "select",
    visible: true,
    zoom: () => {},
  },
  displayName: "Diagram.Context",
});
