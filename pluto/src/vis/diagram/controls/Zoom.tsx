// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import { location } from "@synnaxlabs/x";
import { useViewportStore } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Menu } from "@/vis/diagram/menu";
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
      <LyraMenu.Dialog aria-label="Zoom">
        <LyraMenu.Menu level="small" gap="small">
          <Menu.ZoomItem command="in" />
          <Menu.ZoomItem command="out" />
          <LyraMenu.Divider />
          <Menu.ZoomItem command="fit" />
          <Menu.ZoomItem command="selection" />
          <Menu.ZoomItem command="actual" />
        </LyraMenu.Menu>
      </LyraMenu.Dialog>
    </Dialog.Frame>
  );
};
