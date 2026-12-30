// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/problem/Badges.css";

import { Badge } from "@synnaxlabs/lyra/badge";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Lost, Report } from "@/vis/problem/report";
import { Staleness } from "@/vis/staleness";

/** Unknown shows that a state has no data, or names no entry. */
const Unknown = (): ReactElement => (
  <Badge.Badge
    status="warning"
    className={CSS.B("problem-badge")}
    role="img"
    aria-label="Unknown"
  >
    <Status.Indicator variant="warning">
      <Icon.QuestionMark className={CSS.BE("problem-badge", "icon")} />
    </Status.Indicator>
  </Badge.Badge>
);

/** Unset shows a part that needs a channel and has none. Gray: no data is lost. */
const Unset = (): ReactElement => (
  <Badge.Badge
    className={CSS.B("problem-badge")}
    role="img"
    aria-label="No channel set"
  >
    <Icon.None className={CSS.BE("problem-badge", "icon")} />
  </Badge.Badge>
);

export interface BadgesProps {
  stale: boolean;
  unknown?: boolean;
  unset?: boolean;
}

/** Badges shows the badges of a part side by side. */
export const Badges = ({
  stale,
  unknown = false,
  unset = false,
}: BadgesProps): ReactElement => (
  <Flex.Box x align="center" gap="tiny">
    {unset && <Unset />}
    {stale && <Staleness.Badge />}
    {unknown && <Unknown />}
  </Flex.Box>
);

/** @returns the badges that show the problems. */
export const badgesOf = ({
  stale,
  missing,
  unmatched,
  unreadable,
  unset,
}: Lost & Pick<Report, "unset">): BadgesProps => ({
  unset,
  stale: stale.length > 0,
  unknown: missing.length > 0 || unmatched.length > 0 || unreadable.length > 0,
});
