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
import { Text } from "@synnaxlabs/lyra/text";
import { Video } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Vis } from "@/platform/vis";

export interface ControlsProps {
  paused: boolean;
  onPausedChange: (paused: boolean) => void;
}

export const Controls = ({ paused, onPausedChange }: ControlsProps): ReactElement => (
  <Vis.Controls x align="stretch">
    <Video.Sign className={Vis.CONTROLS_PINNED_CLASS} />
    <Button.Toggle
      value={paused}
      onChange={onPausedChange}
      size="small"
      aria-label="Pause video"
      className={paused ? Vis.CONTROLS_PINNED_CLASS : undefined}
      tooltipLocation={location.BOTTOM_LEFT}
      tooltip={
        <Text.Text level="small" color={11}>
          {paused ? "Return to live" : "Pause video"}
          <Shortcut.Text command={Video.PAUSE_COMMAND} level="small" />
        </Text.Text>
      }
    >
      {paused ? <Icon.Play /> : <Icon.Pause />}
    </Button.Toggle>
  </Vis.Controls>
);
