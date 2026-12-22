// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/video/Sign.css";

import { context } from "@synnaxlabs/lyra/context";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Synnax } from "@/synnax";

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

interface SignState {
  paused: boolean;
  stale: boolean;
  /** The time of the picture in nanoseconds, or empty when it is not known. */
  pictureTime: string;
}

const [SignContext, useSignState] = context.create<SignState | null>({
  defaultValue: null,
  displayName: "Video.Sign",
});
/** Holds the state of the picture, or null while the view shows none. */
export { SignContext };

export interface SignProps extends Pick<Text.TextProps, "className"> {}

/**
 * Says whether the picture is live, and how old it is when it is not. Render it within
 * a video view. It shows nothing while the view has no picture.
 */
export const Sign = ({ className }: SignProps): ReactElement | null => {
  const state = useSignState();
  if (state == null) return null;
  const { paused, stale, pictureTime } = state;
  const age = pictureTime === "" ? null : <Age time={pictureTime} />;
  let variant: Status.Variant = "success";
  let content: ReactNode = "Live";
  if (paused) {
    variant = "disabled";
    content = <>Paused{age != null && <>, {age} ago</>}</>;
  } else if (stale) {
    variant = "warning";
    content = <>No new picture{age != null && <> for {age}</>}</>;
  }
  return (
    <Text.Text
      level="small"
      variant="numeric"
      className={CSS.cls(CSS.B("video-sign"), className)}
    >
      <Status.Indicator variant={variant} />
      <span>{content}</span>
    </Text.Text>
  );
};
