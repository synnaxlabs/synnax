// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Status } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import type { ReactElement } from "react";

import { Synnax } from "@/synnax";

/** A status whose details say whether the Driver reaches the hardware. */
export interface ConnectionStatus extends Pick<
  status.Status,
  "variant" | "message" | "description"
> {
  details: { connected: boolean };
}

export interface ConnectionBadgeProps {
  status?: ConnectionStatus;
}

/**
 * Says whether the Driver can reach a piece of hardware, in the color of its status. A
 * tooltip shows the status message and description, except for a success status with no
 * description, whose message only repeats "Connected". With no status, it shows a gray
 * "Unknown" badge with no tooltip. While the Core is out of reach, it shows a gray
 * "Unknown" badge whose tooltip gives the last status.
 */
export const ConnectionBadge = ({ status }: ConnectionBadgeProps): ReactElement => {
  const unknown = Synnax.useUnknownStatus(status);
  if (status == null) return <Badge.Badge>Unknown</Badge.Badge>;
  const { variant, message, description } = unknown ?? status;
  const { connected } = status.details;
  if (unknown == null && connected && variant === "success" && !description)
    return <Badge.Badge status={variant}>Connected</Badge.Badge>;
  return (
    <Tooltip.Dialog location="bottom">
      <Status.Summary
        variant={variant}
        message={message}
        description={description}
        hideIcon
        level="small"
      />
      {unknown != null ? (
        <Badge.Badge>Unknown</Badge.Badge>
      ) : (
        <Badge.Badge status={variant}>
          {connected ? "Connected" : "Disconnected"}
        </Badge.Badge>
      )}
    </Tooltip.Dialog>
  );
};
