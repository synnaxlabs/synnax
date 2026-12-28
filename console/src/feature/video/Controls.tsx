// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/video/Controls.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Video } from "@synnaxlabs/pluto";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";

const SPEEDS = [0.25, 0.5, 1, 2, 4, 8];

interface TooltipProps {
  children: string;
  command: string;
}

const Tooltip = ({ children, command }: TooltipProps): ReactElement => (
  <Text.Text level="small" color={11}>
    {children}
    <Shortcut.Text command={command} level="small" />
  </Text.Text>
);

export const Controls = (): ReactElement => {
  const { live, playing, hasRecording, speed, step, toggle, returnToLive, setSpeed } =
    Video.usePlayback();
  const pinned = live ? undefined : Vis.CONTROLS_PINNED_CLASS;
  const wide = CSS.cls(CSS.BE("video-controls", "wide"), pinned);
  const nextSpeed = SPEEDS[(SPEEDS.indexOf(speed) + 1) % SPEEDS.length];
  let toggleText = "Pause video";
  if (!playing) toggleText = hasRecording ? "Play video" : "Return to live";
  return (
    <Vis.Controls x align="stretch" className={CSS.B("video-controls")}>
      <Video.Sign className={Vis.CONTROLS_PINNED_CLASS} />
      {hasRecording && !live && (
        <>
          <Button.Button size="small" className={pinned} onClick={returnToLive}>
            Live
          </Button.Button>
          <Button.Button
            size="small"
            aria-label="Playback speed"
            className={CSS.cls(CSS.BE("video-controls", "speed"), wide)}
            tooltip="Playback speed"
            tooltipLocation={location.BOTTOM_LEFT}
            onClick={() => setSpeed(nextSpeed)}
          >
            {speed}×
          </Button.Button>
        </>
      )}
      {hasRecording && (
        <>
          <Button.Button
            size="small"
            aria-label="Step back one frame"
            className={wide}
            tooltip={<Tooltip command={Video.STEP_BACK_COMMAND}>Step back</Tooltip>}
            tooltipLocation={location.BOTTOM_LEFT}
            onClick={() => step(-1)}
          >
            <Icon.StepBack />
          </Button.Button>
          <Button.Button
            size="small"
            aria-label="Step forward one frame"
            className={wide}
            disabled={live}
            tooltip={
              <Tooltip command={Video.STEP_FORWARD_COMMAND}>Step forward</Tooltip>
            }
            tooltipLocation={location.BOTTOM_LEFT}
            onClick={() => step(1)}
          >
            <Icon.StepForward />
          </Button.Button>
        </>
      )}
      <Button.Toggle
        value={!playing}
        onChange={toggle}
        size="small"
        aria-label="Pause video"
        className={pinned}
        tooltipLocation={location.BOTTOM_LEFT}
        tooltip={<Tooltip command={Video.PAUSE_COMMAND}>{toggleText}</Tooltip>}
      >
        {playing ? <Icon.Pause /> : <Icon.Play />}
      </Button.Toggle>
    </Vis.Controls>
  );
};
