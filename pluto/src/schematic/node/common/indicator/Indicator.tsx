// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/indicator/Indicator.css";

import { Badge } from "@synnaxlabs/lyra/badge";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Staleness } from "@/vis/staleness";

/** Unknown shows that a state has no data, or names no entry. */
const Unknown = (): ReactElement => (
  <Badge.Badge
    status="warning"
    className={CSS.B("unknown-badge")}
    role="img"
    aria-label="Unknown"
  >
    <Status.Indicator variant="warning">
      <Icon.QuestionMark className={CSS.BE("unknown-badge", "icon")} />
    </Status.Indicator>
  </Badge.Badge>
);

export interface BadgesProps {
  stale: boolean;
  unknown?: boolean;
}

/** Badges shows the stale and unknown badges side by side. */
export const Badges = ({ stale, unknown = false }: BadgesProps): ReactElement => (
  <Flex.Box x align="center" gap="tiny">
    {stale && <Staleness.Badge />}
    {unknown && <Unknown />}
  </Flex.Box>
);

/**
 * Corner shows the badges of a symbol on the top right corner of its body, or nothing.
 * It takes no room, so a badge that comes or goes moves nothing.
 */
export const Corner = ({
  stale,
  unknown = false,
}: BadgesProps): ReactElement | null => {
  if (!stale && !unknown) return null;
  return (
    <div className={CSS.B("badge-corner")}>
      <Badges stale={stale} unknown={unknown} />
    </div>
  );
};
