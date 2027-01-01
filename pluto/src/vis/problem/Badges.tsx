// Copyright 2027 Synnax Labs, Inc.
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

interface WarningProps {
  label: string;
  icon: Icon.FC;
  /** What the browser shows while a person points at the badge. */
  title?: string;
}

/** Warning shows a problem in yellow. */
const Warning = ({ label, icon: Glyph, title }: WarningProps): ReactElement => (
  <Badge.Badge
    status="warning"
    className={CSS.B("problem-badge")}
    role="img"
    aria-label={label}
    title={title}
  >
    <Status.Indicator variant="warning">
      <Glyph className={CSS.BE("problem-badge", "icon")} />
    </Status.Indicator>
  </Badge.Badge>
);

/** Marks a part whose channel the Core deleted. */
export const DeletedBadge = (): ReactElement => (
  <Warning label="Deleted channel" icon={Icon.Close} />
);

/**
 * Marks a control whose device did not respond to what a person sent from it. No data
 * is lost, so a report of lost data leaves it out.
 */
export const UnappliedBadge = (): ReactElement => (
  <Warning
    label="Not applied"
    title="The device did not report what was sent"
    icon={Icon.Warning}
  />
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
  deleted?: boolean;
  unknown?: boolean;
  unset?: boolean;
  unapplied?: boolean;
}

/** Badges shows the badges of a part side by side. */
export const Badges = ({
  stale,
  deleted = false,
  unknown = false,
  unset = false,
  unapplied = false,
}: BadgesProps): ReactElement => (
  <Flex.Box x align="center" gap="tiny">
    {unset && <Unset />}
    {unapplied && <UnappliedBadge />}
    {deleted && <DeletedBadge />}
    {stale && <Staleness.Badge />}
    {unknown && <Warning label="Unknown" icon={Icon.QuestionMark} />}
  </Flex.Box>
);

/** @returns the badges that show the problems. */
export const badgesOf = ({
  stale,
  missing,
  unmatched,
  unreadable,
  deleted,
  unset,
}: Lost & Pick<Report, "unset">): BadgesProps => ({
  unset,
  deleted: deleted.length > 0,
  stale: stale.length > 0,
  unknown: missing.length > 0 || unmatched.length > 0 || unreadable.length > 0,
});
