// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status as clientStatus } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import type { ReactElement } from "react";

/** The status of something that the Driver connects to, such as a device. */
export interface ConnectionStatus
  extends
    Pick<clientStatus.Status, "variant" | "message">,
    Partial<Pick<clientStatus.Status, "description">> {
  details: { connected: boolean };
}

export interface ConnectionBadgeProps {
  status?: ConnectionStatus;
  tooltipLocation?: Tooltip.DialogProps["location"];
}

/**
 * Says whether the Driver can reach a device, in the color of its status. A tooltip
 * shows the status message and description. A device with no status shows a gray
 * "Unknown" badge with no tooltip.
 */
export const ConnectionBadge = ({
  status,
  tooltipLocation = "bottom",
}: ConnectionBadgeProps): ReactElement => {
  if (status == null) return <Badge.Badge>Unknown</Badge.Badge>;
  return (
    <Tooltip.Dialog location={tooltipLocation}>
      <Base.Summary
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
