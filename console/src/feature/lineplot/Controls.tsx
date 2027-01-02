// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { LinePlot, Viewport } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Hold } from "@/feature/lineplot/hold";
import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const BreaksToggle = (): ReactElement => {
  const key = LinePlot.useKey();
  const breaksHidden = Session.LinePlot.useSelectBreaksHidden();
  const dispatch = Session.useDispatch();
  const handleChange = (shown: boolean): void => {
    dispatch(Session.LinePlot.setBreaksHidden({ key, hidden: !shown }));
  };
  return (
    <Button.Toggle
      value={!breaksHidden}
      onChange={handleChange}
      size="small"
      tooltip={`${breaksHidden ? "Show" : "Hide"} breaks`}
      tooltipLocation={location.BOTTOM_LEFT}
    >
      <Icon.SplitX />
    </Button.Toggle>
  );
};

export interface ControlsProps {
  hasAnnotations: boolean;
  hasBreaks: boolean;
}

export const Controls = ({
  hasAnnotations,
  hasBreaks,
}: ControlsProps): ReactElement => {
  const key = LinePlot.useKey();
  const { enableTooltip, clickMode, hold } = Session.LinePlot.useSelectControlState();
  const annotationsVisible = Session.LinePlot.useSelectAnnotationsVisible();
  const mode = Session.LinePlot.useSelectViewportMode();
  const measureMode = Session.LinePlot.useSelectMeasureMode();
  const legend = LinePlot.useLegend();
  const dispatch = Session.useDispatch();

  const handleModeChange = (mode: Viewport.Mode): void => {
    dispatch(Session.LinePlot.setViewportMode({ key, mode }));
  };

  const handleTooltipChange = (enabled: boolean): void => {
    dispatch(Session.LinePlot.setControlEnableTooltip({ key, enabled }));
  };

  const handleZoomReset = (): void => {
    dispatch(Session.LinePlot.setViewport({ key }));
  };

  const handleHoldChange = (hold: boolean): void => {
    dispatch(Session.LinePlot.setControlHold({ key, hold }));
  };

  const handleAnnotationsVisibilityChange = (visible: boolean): void => {
    dispatch(Session.LinePlot.setRangeAnnotationsVisible({ key, visible }));
  };

  const handleToggleMeasure = (): void => {
    dispatch(Session.LinePlot.toggleControlClickMode({ key, mode: "measure" }));
  };

  const handleSelectFirstPoint = (): void => {
    dispatch(Session.LinePlot.setMeasureMode({ key, mode: "one" }));
  };

  const handleSelectSecondPoint = (): void => {
    dispatch(Session.LinePlot.setMeasureMode({ key, mode: "two" }));
  };

  const gestures = Viewport.DEFAULT_GESTURES[mode];

  return (
    <Vis.Controls>
      <Flex.Box x gap="small" wrap justify="end">
        <Viewport.SelectMode
          value={mode}
          onChange={handleModeChange}
          gestures={gestures}
          tooltipLocation={location.BOTTOM_LEFT}
        />
        <Button.Button
          onClick={handleZoomReset}
          tooltipLocation={location.BOTTOM_LEFT}
          tooltip={
            <Text.Text level="small" color={11}>
              Reset zoom
              <Shortcut.Text
                binding={Viewport.bindingOf(gestures.zoomReset[0])}
                el="span"
              />
            </Text.Text>
          }
          size="small"
        >
          <Icon.Expand />
        </Button.Button>
        <Button.Toggle
          value={enableTooltip}
          onChange={handleTooltipChange}
          size="small"
          tooltip="Show tooltip on hover"
          tooltipLocation={location.BOTTOM_LEFT}
        >
          <Icon.Tooltip />
        </Button.Toggle>
        {hasAnnotations && (
          <Button.Toggle
            value={annotationsVisible}
            onChange={handleAnnotationsVisibilityChange}
            size="small"
            tooltip={`${annotationsVisible ? "Hide" : "Show"} range annotations`}
            tooltipLocation={location.BOTTOM_LEFT}
          >
            <Icon.Range />
          </Button.Toggle>
        )}
        {hasBreaks && <BreaksToggle />}
        <Button.Toggle
          value={clickMode != null}
          tooltip={`${clickMode != null ? "Close" : "Open"} measure tool`}
          tooltipLocation={location.BOTTOM_LEFT}
          onChange={handleToggleMeasure}
          size="small"
        >
          <Icon.Rule />
        </Button.Toggle>
        <Button.Toggle
          value={hold}
          onChange={handleHoldChange}
          tooltipLocation={location.BOTTOM_LEFT}
          size="small"
          className={CSS.cls(hold && Vis.CONTROLS_PINNED_CLASS)}
          tooltip={
            <Text.Text level="small" color={11}>
              {`${hold ? "Resume" : "Pause"} live plotting`}
              <Shortcut.Text command={Hold.COMMAND} level="small" />
            </Text.Text>
          }
        >
          {hold ? <Icon.Play /> : <Icon.Pause />}
        </Button.Toggle>
      </Flex.Box>
      {clickMode === "measure" && (
        <Flex.Box x pack className={CSS.BE("control", "measure")}>
          <Button.Toggle
            size="small"
            value={measureMode === "one"}
            tooltip={
              <Shortcut.Text
                command={LinePlot.Measure.FIRST_POINT_COMMAND}
                level="small"
                color={11}
              >
                Select first point
              </Shortcut.Text>
            }
            tooltipLocation={location.BOTTOM_LEFT}
            onChange={handleSelectFirstPoint}
          >
            1
          </Button.Toggle>
          <Button.Toggle
            size="small"
            tooltipLocation={location.BOTTOM_LEFT}
            value={measureMode === "two"}
            tooltip={
              <Shortcut.Text
                command={LinePlot.Measure.SECOND_POINT_COMMAND}
                level="small"
                color={11}
              >
                Select second point
              </Shortcut.Text>
            }
            onChange={handleSelectSecondPoint}
          >
            2
          </Button.Toggle>
        </Flex.Box>
      )}
      {/* A shown legend already says which lines lost data. */}
      <Vis.Problems pinned={legend.hidden} />
    </Vis.Controls>
  );
};
Controls.displayName = "Controls";
