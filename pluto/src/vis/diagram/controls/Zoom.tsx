// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Menu } from "@synnaxlabs/lyra/menu";
import { location } from "@synnaxlabs/x";
import { useViewportStore } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { ZoomItem } from "@/vis/diagram/menu/ZoomItem";
import { selectZoom } from "@/vis/diagram/util";

export interface ZoomProps extends Pick<
  Dialog.FrameProps,
  "visible" | "onVisibleChange" | "className"
> {}

/**
 * The zoom level, as a button that opens the zoom commands. The menu stays open after
 * a pick, so a person can step the zoom more than once.
 */
export const Zoom = (props: ZoomProps): ReactElement => {
  const zoom = useViewportStore(selectZoom);
  return (
    <Dialog.Frame pack {...props}>
      <Dialog.Trigger
        hideCaret
        size="small"
        tooltip="Zoom"
        tooltipLocation={location.BOTTOM_LEFT}
        aria-label="Zoom"
      >
        <span className={CSS.BE("diagram", "zoom-level")}>
          <span>{Math.round(zoom * 100)}%</span>
        </span>
      </Dialog.Trigger>
      <Menu.Dialog aria-label="Zoom">
        <Menu.Menu level="small" gap="small">
          <ZoomItem command="in" />
          <ZoomItem command="out" />
          <Menu.Divider />
          <ZoomItem command="fit" />
          <ZoomItem command="selection" />
          <ZoomItem command="actual" />
        </Menu.Menu>
      </Menu.Dialog>
    </Dialog.Frame>
  );
};
