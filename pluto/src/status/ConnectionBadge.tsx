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

/** A status whose details say whether the Driver reaches the hardware. */
export interface ConnectionStatus extends Pick<
  status.Status,
  "variant" | "message" | "description"
> {
  details: { connected: boolean };
}

export interface ConnectionBadgeProps {
  status?: ConnectionStatus;
  tooltipLocation?: Tooltip.DialogProps["location"];
}

/**
 * Says whether the Driver can reach a piece of hardware, in the color of its status. A
 * tooltip shows the status message and description. With no status, it shows a gray
 * "Unknown" badge with no tooltip.
 */
export const ConnectionBadge = ({
  status,
  tooltipLocation = "bottom",
}: ConnectionBadgeProps): ReactElement => {
  if (status == null) return <Badge.Badge>Unknown</Badge.Badge>;
  return (
    <Tooltip.Dialog location={tooltipLocation}>
      <Status.Summary
        variant={status.variant}
        message={status.message}
        description={status.description}
        hideIcon
        level="small"
      />
      <Badge.Badge status={status.variant}>
        {status.details.connected ? "Connected" : "Disconnected"}
      </Badge.Badge>
    </Tooltip.Dialog>
  );
};
