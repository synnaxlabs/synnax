// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type calculation, status } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Calculation } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

interface FaultProps extends Pick<Tooltip.DialogProps, "location"> {
  /** The calculation that writes the channel, if one does. */
  calculation?: calculation.Key;
}

/** Shows why the calculation that writes a channel fails. */
export const Fault = ({
  calculation: key,
  location,
}: FaultProps): ReactElement | null => {
  const { data } = Calculation.useResultStatus(key == null ? null : { key });
  const variant = status.keepVariants(data?.variant, ["error", "warning"]);
  if (variant == null) return null;
  return (
    <Tooltip.Dialog location={location}>
      <Status.Summary
        variant={variant}
        message={data?.message}
        description={data?.description}
        hideIcon
        level="small"
        weight={450}
      />
      <Status.Indicator variant={variant} />
    </Tooltip.Dialog>
  );
};
