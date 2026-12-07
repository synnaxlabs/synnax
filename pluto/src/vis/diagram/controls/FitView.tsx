// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Viewport as BaseViewport } from "@/viewport";
import { useContext } from "@/vis/diagram/Context";
import { View } from "@/vis/diagram/view";

const FIT_VIEW_BINDING = BaseViewport.bindingOf(
  BaseViewport.ZOOM_GESTURES.zoomReset[0],
);

export interface FitViewProps extends Omit<
  Button.ToggleProps,
  "children" | "onChange" | "value"
> {}

export const FitView = ({ onClick, ...rest }: FitViewProps): ReactElement => {
  const fitView = View.useFit();
  const { fitViewOnResize, setFitViewOnResize, fitViewOptions } = useContext();
  return (
    <Button.Toggle
      onClick={(e) => {
        fitView(fitViewOptions);
        onClick?.(e);
      }}
      tooltip={tooltip}
      aria-label="Fit view to contents"
      tooltipLocation={location.BOTTOM_LEFT}
      size="small"
      {...rest}
      value={fitViewOnResize}
      onChange={setFitViewOnResize}
    >
      <Icon.Expand />
    </Button.Toggle>
  );
};

const tooltip = (
  <Shortcut.Text binding={FIT_VIEW_BINDING} level="small">
    Fit view to contents
  </Shortcut.Text>
);
