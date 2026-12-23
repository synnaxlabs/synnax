// Copyright 2026 Synnax Labs, Inc.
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
import { Control, Diagram, Schematic } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { LensPicker, type LensPickerProps } from "@/feature/schematic/LensPicker";
import { CSS } from "@/platform/css";
import { Framer } from "@/platform/framer";
import { Vis } from "@/platform/vis";
import { Session } from "@/session";

const ControlToggleButton = (): ReactElement => {
  const isAcquired = Session.Schematic.useSelectControlIsAcquired();
  const { acquire, release } = Control.useContext();
  const handleChange = (v: boolean) => (v ? acquire() : release());
  return (
    <Button.Toggle
      value={isAcquired}
      onChange={handleChange}
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      tooltip={`${isAcquired ? "Release" : "Acquire"} control`}
    >
      <Icon.Circle />
    </Button.Toggle>
  );
};

const TooltipsToggleButton = (): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const tooltipsDisabled = Session.Schematic.useSelectTooltipsDisabled();
  const handleChange = (enabled: boolean) =>
    dispatch(
      Session.Schematic.setTooltipsDisabled({ key, tooltipsDisabled: !enabled }),
    );
  return (
    <Button.Toggle
      value={!tooltipsDisabled}
      onChange={handleChange}
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      tooltip={`${tooltipsDisabled ? "Show" : "Hide"} tooltips`}
    >
      <Icon.Tooltip />
    </Button.Toggle>
  );
};

// Each pack stays shown while its menu is open, as the menu draws outside the tab.
const SnapControls = (): ReactElement => {
  const { disabled } = Session.Schematic.useSelectSnap();
  const [modeVisible, setModeVisible] = useState(false);
  // The mode button hides while snapping is off, so its menu closes with it.
  if (disabled && modeVisible) setModeVisible(false);
  return (
    <Flex.Box x pack className={CSS.cls(modeVisible && Vis.CONTROLS_PINNED_CLASS)}>
      <Diagram.Controls.SnapMode
        visible={modeVisible}
        onVisibleChange={setModeVisible}
      />
      <Diagram.Controls.ToggleSnap />
    </Flex.Box>
  );
};

const ZoomControls = (): ReactElement => {
  const [zoomVisible, setZoomVisible] = useState(false);
  return (
    <Flex.Box x pack className={CSS.cls(zoomVisible && Vis.CONTROLS_PINNED_CLASS)}>
      <Diagram.Controls.FitView />
      <Diagram.Controls.Zoom visible={zoomVisible} onVisibleChange={setZoomVisible} />
    </Flex.Box>
  );
};

export interface ControlsProps {
  lensPreview: LensPickerProps["preview"];
  onLensPreview: LensPickerProps["onPreview"];
}

export const Controls = ({
  lensPreview,
  onLensPreview,
}: ControlsProps): ReactElement => {
  const lens = Session.Schematic.useSelectLens();
  const isAcquired = Session.Schematic.useSelectControlIsAcquired();
  const { canEdit, isCurrentlyEditable } = Session.Schematic.useSelectEditable();
  const canControl = Framer.useCanCommand();
  return (
    <Vis.Controls x>
      {!isCurrentlyEditable && (
        <Flex.Box x className={CSS.cls(lens !== "all" && Vis.CONTROLS_PINNED_CLASS)}>
          <LensPicker preview={lensPreview} onPreview={onLensPreview} />
        </Flex.Box>
      )}
      {isCurrentlyEditable && <SnapControls />}
      {isCurrentlyEditable && <Diagram.Controls.SelectViewportMode />}
      <ZoomControls />
      <TooltipsToggleButton />
      <Flex.Box x pack className={CSS.cls(isAcquired && Vis.CONTROLS_PINNED_CLASS)}>
        {canEdit && <Diagram.Controls.ToggleEdit disabled={isAcquired} />}
        {canControl && <ControlToggleButton />}
      </Flex.Box>
    </Vis.Controls>
  );
};
Controls.displayName = "Schematic.Controls";
