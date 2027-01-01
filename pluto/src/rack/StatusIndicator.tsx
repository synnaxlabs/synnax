// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/rack/StatusIndicator.css";

import type { rack } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { useEffect, useRef } from "react";

import { CSS } from "@/css";
import { Synnax } from "@/synnax";

export interface StatusIndicatorProps {
  status?: rack.Status;
  tooltipLocation?: Tooltip.DialogProps["location"];
}

/**
 * The heart of a rack in the color of its Driver's status, with the message in a
 * tooltip. While the Core is out of reach, the heart is gray and the tooltip gives the
 * last status.
 */
export const StatusIndicator = ({
  status,
  tooltipLocation = "right",
}: StatusIndicatorProps) => {
  const heartRef = useRef<SVGSVGElement>(null);
  const unknown = Synnax.useUnknownStatus(status);
  const variant = (unknown ?? status)?.variant ?? "disabled";
  const heartStyle = { color: Status.VARIANT_COLORS[variant] };
  useEffect(() => {
    if (variant !== "success") return;
    const heart = heartRef.current;
    if (!heart) return;
    heart.classList.remove(CSS.BEM("rack", "heartbeat", "beat"));
    requestAnimationFrame(() =>
      heart.classList.add(CSS.BEM("rack", "heartbeat", "beat")),
    );
  }, [status]);
  return (
    <Tooltip.Dialog location={tooltipLocation}>
      <Status.Summary
        variant={variant}
        description={unknown?.description}
        hideIcon
        level="small"
        weight={450}
      >
        {(unknown ?? status)?.message}
      </Status.Summary>
      <Icon.Heart
        ref={heartRef}
        className={CSS.BE("rack", "heartbeat")}
        style={heartStyle}
      />
    </Tooltip.Dialog>
  );
};
