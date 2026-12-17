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

export interface IndicatorProps {
  status?: Pick<clientStatus.Status, "variant" | "message">;
  tooltipLocation?: Tooltip.DialogProps["location"];
}

export const Indicator = ({ status, tooltipLocation = "right" }: IndicatorProps) => {
  const variant = status?.variant ?? "disabled";
  const message = status?.message ?? "Device status unknown";
  return (
    <Tooltip.Dialog location={tooltipLocation}>
      <Base.Summary variant={variant} hideIcon level="small" weight={450}>
        {message}
      </Base.Summary>
      <Base.Indicator variant={variant} className={CSS.BE("status", "indicator")} />
    </Tooltip.Dialog>
  );
};
