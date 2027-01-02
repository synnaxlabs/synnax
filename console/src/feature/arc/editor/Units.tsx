// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, channel } from "@synnaxlabs/client";
import { Access, Arc } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";

/** The channels that got another unit since the numbers of the Arc were written. */
export const Units = (): ReactElement => {
  const canUpdate = Access.useUpdateGranted(arc.resourceID(Arc.useKey()));
  const dispatch = Arc.useSingleDispatch();
  const units = Arc.useUnits();
  // Redeploy asks about the channels that got their first unit.
  const asks = Arc.useType() === "automation";
  const uses = units.filter(({ unit }) => !asks || unit !== channel.IGNORED_UNIT);
  return (
    <Channel.UnitUses
      uses={uses}
      onFollow={(key) => dispatch(arc.followUnit({ channel: key }))}
      disabled={!canUpdate}
      className={CSS.BE("arc-editor", "units")}
    />
  );
};
