// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/Preview.css";

import { type channel, framer } from "@synnaxlabs/client";
import { Access, Value } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";
import { Vis } from "@/platform/vis";

const WAIT = TimeSpan.milliseconds(150);

export interface PreviewProps {
  channel: channel.Key;
}

/**
 * Shows the newest value and a small plot of a channel. It holds its room from the
 * start, and reads and draws only after it has been mounted for a moment, so a result
 * that the user passes costs nothing. It shows nothing to a user who cannot read the
 * data of the channel.
 */
export const Preview = ({ channel }: PreviewProps): ReactElement | null => {
  const canRead = Access.useRetrieveGranted(framer.resourceID(channel.toString()));
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    const timeout = setTimeout(() => setSettled(true), WAIT.milliseconds);
    return () => clearTimeout(timeout);
  }, []);
  if (!canRead) return null;
  return (
    <div className={CSS.B("channel-preview")}>
      {settled && (
        <Vis.InlineCanvas>
          <Value.Preview channel={channel} />
        </Vis.InlineCanvas>
      )}
    </div>
  );
};
