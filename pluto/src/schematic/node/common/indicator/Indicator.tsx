// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/indicator/Indicator.css";

import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import { Problem } from "@/vis/problem";

const BODY_CLASS = CSS.BM("node-indicator", "beside-body");

interface Problems extends Problem.Lost, Pick<Problem.Report, "unset"> {
  /** Whether the device did not respond to what a person sent from the symbol. */
  unapplied?: boolean;
}

export interface NamedProps extends Problems {
  /** What the badges sit beside. Defaults to the name. */
  beside?: "name" | "body";
}

/**
 * Named shows the badges of a symbol beside its name, on the side away from the symbol.
 * Render it in the item that holds the name. A name inside the drawing has no room
 * beside it, so render it beside the body there. It takes no room, so a badge that
 * comes or goes moves nothing.
 */
export const Named = ({
  beside = "name",
  unapplied,
  ...problems
}: NamedProps): ReactElement => {
  const badges = (
    <Problem.Badges {...Problem.badgesOf(problems)} unapplied={unapplied} />
  );
  if (beside === "name")
    return <Grid.Beside className={CSS.B("node-indicator")}>{badges}</Grid.Beside>;
  return <div className={CSS.cls(CSS.B("node-indicator"), BODY_CLASS)}>{badges}</div>;
};

/**
 * Unnamed shows the badges of a symbol that shows no name at the right of its body. It
 * leaves out a problem that a named symbol shows for the same channel.
 */
export const Unnamed = ({
  stale,
  missing,
  unmatched,
  unreadable,
  deleted,
  unset = false,
  unapplied = false,
}: Problems): ReactElement | null => {
  const showsStale = !Problem.useIsRepeated("stale", stale);
  const showsMissing = !Problem.useIsRepeated("missing", missing);
  const showsUnmatched = !Problem.useIsRepeated("unmatched", unmatched);
  const showsUnreadable = !Problem.useIsRepeated("unreadable", unreadable);
  const showsDeleted = !Problem.useIsRepeated("deleted", deleted);
  const showsUnknown = showsMissing || showsUnmatched || showsUnreadable;
  if (!showsStale && !showsUnknown && !showsDeleted && !unset && !unapplied)
    return null;
  return (
    <div className={CSS.cls(CSS.B("node-indicator"), BODY_CLASS)}>
      <Problem.Badges
        stale={showsStale}
        deleted={showsDeleted}
        unknown={showsUnknown}
        unset={unset}
        unapplied={unapplied}
      />
    </div>
  );
};
