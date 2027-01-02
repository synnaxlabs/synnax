// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Preview.css";

import { type channel, framer } from "@synnaxlabs/client";
import { Access, Readout } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useSettled } from "@/feature/channel/useSettled";
import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";

export interface PreviewProps {
  channel: channel.Key;
}

/**
 * Shows the newest value and a small plot of a channel. It holds its room from the
 * start, and reads and draws only once the highlight settles. It shows nothing to a
 * user who cannot read the data of the channel.
 */
export const Preview = ({ channel }: PreviewProps): ReactElement | null => {
  const canRead = Access.useRetrieveGranted(framer.resourceID(channel.toString()));
  const settled = useSettled();
  if (!canRead) return null;
  return (
    <div className={CSS.B("channel-preview")}>
      {settled && (
        <Vis.InlineCanvas>
          <Readout.Preview channel={channel} />
        </Vis.InlineCanvas>
      )}
    </div>
  );
};
