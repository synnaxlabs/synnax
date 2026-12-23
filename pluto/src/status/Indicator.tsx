// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/status/Indicator.css";

import type { status as clientStatus } from "@synnaxlabs/client";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";

import { CSS } from "@/css";
import { Synnax } from "@/synnax";

export interface IndicatorProps {
  status?: Pick<clientStatus.Status, "variant" | "message">;
  tooltipLocation?: Tooltip.DialogProps["location"];
  /** Whether nothing checks the device, so its status holds in an outage. */
  connectionless?: boolean;
}

/**
 * The status dot of a device, with the message in a tooltip. While the Core is out of
 * reach, the dot is gray and the tooltip gives the last status.
 */
export const Indicator = ({
  status,
  tooltipLocation = "right",
  connectionless = false,
}: IndicatorProps) => {
  const unknown = Synnax.useUnknownStatus(connectionless ? null : status);
  const { variant, message } = unknown ??
    status ?? { variant: "disabled", message: "Device status unknown" };
  return (
    <Tooltip.Dialog location={tooltipLocation}>
      <Base.Summary
        variant={variant}
        description={unknown?.description}
        hideIcon
        level="small"
        weight={450}
      >
        {message}
      </Base.Summary>
      <Base.Indicator variant={variant} className={CSS.BE("status", "indicator")} />
    </Tooltip.Dialog>
  );
};
