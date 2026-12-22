// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  Diagram,
  Panel as PlutoPanel,
  Schematic as Base,
  Viewport,
} from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Controller } from "@/feature/schematic/Controller";
import { Controls } from "@/feature/schematic/Controls";
import { EditCommands } from "@/feature/schematic/EditCommands";
import { Layers } from "@/feature/schematic/layers";
import { Legend } from "@/feature/schematic/Legend";
import { CanvasMenu } from "@/feature/schematic/menu/CanvasMenu";
import { Navigate } from "@/feature/schematic/navigate";
import { Empty } from "@/platform/empty";
import type { Panel } from "@/platform/panel";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

// The controls stand over the top of the canvas, so a fit ends below them. A small
// schematic stays in the center, as the padding only pushes what would go under it.
const FIT_VIEW_OPTIONS: Diagram.FitViewOptions = {
  maxZoom: 1,
  padding: { top: "48px", x: "2.4%", bottom: "2.4%" },
};

const EmptyContent = (): ReactElement => {
  const key = Base.useKey();
  const dispatch = Session.useDispatch();
  const { canEdit } = Session.Schematic.useSelectEditable();
  const handleStartEditing = () => {
    dispatch(Session.Schematic.setEditable({ key, editable: true }));
    dispatch(Session.Schematic.selectToolbarTab({ key, tab: "symbols" }));
    dispatch(Session.Nav.showBottom({}));
  };
  return (
    <Empty.Action
      message="No symbols in this schematic"
      action={canEdit ? "Start editing" : ""}
      onClick={handleStartEditing}
    />
  );
};

const Internal = (): ReactElement => {
  const key = Base.useKey();
  const dispatch = Session.useDispatch();
  const viewport = Session.Schematic.useSelectViewport();
  const selected = Session.Schematic.useSelectSelected();
  const fitViewOnResize = Session.Schematic.useSelectFitViewOnResize();
  const tooltipsDisabled = Session.Schematic.useSelectTooltipsDisabled();
  const snap = Session.Schematic.useSelectSnap();
  const visible = Session.Panel.useSelectIsTabVisible();
  const { isCurrentlyEditable } = Session.Schematic.useSelectEditable();

  const handleSelectionChange = (
    selected: string[],
    { placed }: Base.SelectionOptions = {},
  ) => dispatch(Session.Schematic.setSelected({ key, selected, placed }));

  const handleViewportChange = (viewport: Diagram.Viewport) =>
    dispatch(Session.Schematic.setViewport({ key, viewport }));

  const handleEditableChange = (editable: boolean) =>
    dispatch(Session.Schematic.setEditable({ key, editable }));

  const handleFitViewOnResizeChange = (fitViewOnResize: boolean) =>
    dispatch(Session.Schematic.setFitViewOnResize({ key, fitViewOnResize }));

  const handleViewportModeChange = (mode: Viewport.Mode) =>
    dispatch(Session.Schematic.setViewportMode({ key, mode }));

  const handleSnapChange = (snap: Diagram.snap.State) =>
    dispatch(Session.Schematic.setSnap({ key, snap }));

  const gestures = Viewport.DEFAULT_GESTURES[viewport.mode];

  const handleDoubleClick = () => {
    if (isCurrentlyEditable) dispatch(Session.Nav.showBottom({}));
  };

  const handleNodeClickAction = Navigate.useHandleNodeClick(key);

  const handleNodeClick = (_: React.MouseEvent, node: { id: string }) =>
    handleNodeClickAction(node.id, false);

  const handleNodeDoubleClick = (_: React.MouseEvent, node: { id: string }) =>
    handleNodeClickAction(node.id, true);

  return (
    <Controller>
      <Base.Schematic
        menu={<CanvasMenu />}
        selected={selected}
        onSelectionChange={handleSelectionChange}
        viewportMode={viewport.mode}
        onViewportModeChange={handleViewportModeChange}
        viewport={viewport}
        onViewportChange={handleViewportChange}
        editable={isCurrentlyEditable}
        onEditableChange={handleEditableChange}
        fitViewOptions={FIT_VIEW_OPTIONS}
        fitViewOnResize={fitViewOnResize}
        setFitViewOnResize={handleFitViewOnResizeChange}
        tooltipsDisabled={tooltipsDisabled}
        snap={snap}
        onSnapChange={handleSnapChange}
        gestures={gestures}
        onDoubleClick={handleDoubleClick}
        onNodeClick={handleNodeClick}
        onNodeDoubleClick={handleNodeDoubleClick}
        visible={visible}
        emptyContent={isCurrentlyEditable ? undefined : <EmptyContent />}
      >
        {isCurrentlyEditable && <Diagram.Background />}
        {isCurrentlyEditable && <EditCommands />}
        <Diagram.Overlay>
          {isCurrentlyEditable && <Layers.Panel />}
          <Controls />
        </Diagram.Overlay>
      </Base.Schematic>
      <Legend />
    </Controller>
  );
};

export const Schematic: Panel.Content = () => {
  const { key } = PlutoPanel.useTabResource();
  return (
    <Vis.GPUBoundary name="Schematics">
      <Base.Suspended schematicKey={key}>
        <Internal />
      </Base.Suspended>
    </Vis.GPUBoundary>
  );
};
