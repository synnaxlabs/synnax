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
import { Problem } from "@/vis/problem";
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

/** @returns the badges that show the problems. */
export const badgesOf = ({
  stale,
  missing,
  unmatched,
  unreadable,
}: Problem.Lost): BadgesProps => ({
  stale: stale.length > 0,
  unknown: missing.length > 0 || unmatched.length > 0 || unreadable.length > 0,
});

export interface NamedProps extends Problem.Lost {
  /** What the badges sit beside. Defaults to the name. */
  beside?: "name" | "body";
}

/**
 * Named shows the badges of a symbol beside its name, on the side away from the symbol.
 * Render it in the item that holds the name. A name inside the drawing has no room
 * beside it, so render it beside the body there. It takes no room, so a badge that
 * comes or goes moves nothing.
 */
export const Named = ({ beside = "name", ...problems }: NamedProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.B("node-indicator"),
      CSS.BM("node-indicator", `beside-${beside}`),
    )}
  >
    <Badges {...badgesOf(problems)} />
  </div>
);

/**
 * Unnamed shows the badges of a symbol that shows no name at the right of its body. It
 * leaves out a problem that a named symbol shows for the same channel.
 */
export const Unnamed = ({
  stale,
  missing,
  unmatched,
  unreadable,
}: Problem.Lost): ReactElement | null => {
  const showsStale = !Problem.useIsRepeated("stale", stale);
  const showsMissing = !Problem.useIsRepeated("missing", missing);
  const showsUnmatched = !Problem.useIsRepeated("unmatched", unmatched);
  const showsUnreadable = !Problem.useIsRepeated("unreadable", unreadable);
  const showsUnknown = showsMissing || showsUnmatched || showsUnreadable;
  if (!showsStale && !showsUnknown) return null;
  return (
    <div
      className={CSS.cls(
        CSS.B("node-indicator"),
        CSS.BM("node-indicator", "beside-body"),
      )}
    >
      <Badges stale={showsStale} unknown={showsUnknown} />
    </div>
  );
};
