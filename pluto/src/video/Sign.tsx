// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/video/Sign.css";

import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Synnax } from "@/synnax";
import { usePlayback } from "@/video/playback";

interface AgeProps {
  /** The time of the picture on the Core's clock, in nanoseconds. */
  time: string;
}

const Age = ({ time }: AgeProps): string => {
  // The hook counts on the local clock, so the stamp moves by the measured skew.
  const { clockSkew } = Synnax.useConnectionStatus().details;
  const local = new TimeStamp(BigInt(time)).add(clockSkew);
  return Telem.Text.useTimeSpanSince(local).toString("semantic");
};

export interface SignProps extends Pick<Text.TextProps, "className"> {}

/**
 * Says the time of a recorded picture, or how old a live one is while it is paused or
 * late. Render it within a video view. It shows nothing while the picture is live.
 */
export const Sign = ({ className }: SignProps): ReactElement | null => {
  const { live, hasRecording, playing, time, gap, age, picture } = usePlayback();
  let content: ReactNode;
  if (!live && hasRecording)
    content = (
      <>
        <span className={CSS.BE("video-sign", "time")}>{time}</span>
        {gap && age !== "" && (
          <span className={CSS.BE("video-sign", "gap")}>
            Not recorded, picture from {age} before
          </span>
        )}
      </>
    );
  else if (picture == null || (playing && !picture.stale)) return null;
  else {
    const since = picture.time === "" ? null : <Age time={picture.time} />;
    content = (
      <>
        <Status.Indicator variant={playing ? "warning" : "disabled"} />
        {playing ? (
          <span>No new picture{since != null && <> for {since}</>}</span>
        ) : (
          <span>Paused{since != null && <> {since} ago</>}</span>
        )}
      </>
    );
  }
  return (
    <Text.Text
      level="small"
      variant="numeric"
      className={CSS.cls(CSS.B("video-sign"), className)}
    >
      {content}
    </Text.Text>
  );
};
