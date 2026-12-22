// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/video/Sign.css";

import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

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

export interface SignProps {
  paused: boolean;
  stale: boolean;
  /** The time of the picture in nanoseconds, or empty when it is not known. */
  pictureTime: string;
}

/** Says whether the picture is live, and how old it is when it is not. */
export const Sign = ({ paused, stale, pictureTime }: SignProps): ReactElement => {
  const age = pictureTime === "" ? null : <Age time={pictureTime} />;
  if (paused)
    return (
      <Text.Text level="small" variant="numeric" className={CSS.B("video-sign")}>
        <Icon.Pause />
        <span>Paused{age != null && <>, {age} ago</>}</span>
      </Text.Text>
    );
  if (stale)
    return (
      <Text.Text level="small" variant="numeric" className={CSS.B("video-sign")}>
        <Status.Indicator variant="warning" />
        <span>No new picture{age != null && <> for {age}</>}</span>
      </Text.Text>
    );
  return (
    <Text.Text level="small" className={CSS.B("video-sign")}>
      <Status.Indicator variant="success" />
      Live
    </Text.Text>
  );
};
