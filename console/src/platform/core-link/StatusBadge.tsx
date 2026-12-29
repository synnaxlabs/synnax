// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Status } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Synnax } from "@synnaxlabs/pluto";
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

/** Props for {@link StatusBadge}. */
export interface StatusBadgeProps {
  status?: link.Status;
}

/**
 * Says in one word whether a link to another Core is up. A tooltip says why it is not.
 * While this Core is out of reach, the badge is gray and the tooltip gives the last
 * status.
 */
export const StatusBadge = ({ status }: StatusBadgeProps): ReactElement => {
  const unknown = Synnax.useUnknownStatus(status);
  if (status == null) return <Badge.Badge>Unknown</Badge.Badge>;
  const { variant, message, description } = unknown ?? status;
  const badge = (
    <Badge.Badge status={variant}>{unknown == null ? message : "Unknown"}</Badge.Badge>
  );
  if (primitive.isZero(description)) return badge;
  return (
    <Tooltip.Dialog location="bottom">
      <Status.Summary
        variant={variant}
        message={message}
        description={description}
        hideIcon
        level="small"
      />
      {badge}
    </Tooltip.Dialog>
  );
};
