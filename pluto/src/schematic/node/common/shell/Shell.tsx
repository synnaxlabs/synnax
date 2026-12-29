// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, schematic } from "@synnaxlabs/client";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import type { location } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { Deleted } from "@/schematic/node/common/deleted";
import { Grid } from "@/schematic/node/common/grid";
import { Indicator } from "@/schematic/node/common/indicator";
import { Label } from "@/schematic/node/common/label";
import { Places } from "@/schematic/node/common/places";
import type { NodeProps } from "@/schematic/node/spec";
import { Problem } from "@/vis/problem";

const NONE: channel.Key[] = [];

type ShellConfig = Pick<schematic.LabeledConfig, "label" | "places">;

export interface ShellProps
  extends
    Pick<
      NodeProps<ShellConfig>,
      "nodeKey" | "name" | "onNameChange" | "onConfigChange" | "selected" | "config"
    >,
    Partial<Problem.Lost> {
  /** grid is how the body turns, resizes, and holds its items. */
  grid?: Omit<
    Grid.GridProps,
    "nodeKey" | "editable" | "places" | "onPlacesChange" | "children"
  >;
  /** deleted is true when the Core deleted a channel of the symbol. */
  deleted?: boolean;
  /** unset is true when the symbol needs a channel and has none. */
  unset?: boolean;
  /** Where the label sits until a person moves it. */
  labelLocation?: location.Location;
  /** leading holds the items that come before the label on a side that has both. */
  leading?: ReactNode;
  children: ReactNode;
}

/**
 * Shell is what every symbol with a label shares: the grid with its label, its badges,
 * and the note of a deleted channel. Its children are the body and any other items.
 */
export const Shell = ({
  nodeKey,
  name,
  onNameChange,
  onConfigChange,
  selected,
  config: { label, places },
  grid,
  stale = NONE,
  missing = NONE,
  unmatched = NONE,
  unreadable = NONE,
  deleted = false,
  unset = false,
  labelLocation = "top",
  leading,
  children,
}: ShellProps): ReactElement => {
  // A symbol draws again on each live value, so its report stays the same until a
  // problem changes.
  const report = useMemoDeepEqual<Problem.Report>({
    name: Label.drawnText(label, name),
    stale,
    missing: Problem.useMissing(missing),
    unmatched,
    unreadable,
    deleted,
    unset,
  });
  const indicated = unset || Problem.isShown(report);
  Problem.useReport(nodeKey, indicated || deleted ? report : null);
  const named = report.name !== "";
  const inside = Places.isLabelInside(places, labelLocation, grid?.allowCenter);
  return (
    <Grid.Grid
      {...grid}
      nodeKey={nodeKey}
      editable={selected}
      places={places}
      onPlacesChange={onConfigChange}
    >
      {leading}
      <Label.Label
        config={label}
        name={name}
        onChange={onConfigChange}
        onNameChange={onNameChange}
        location={labelLocation}
      >
        {indicated && !inside && <Indicator.Named {...report} />}
      </Label.Label>
      {indicated && named && inside && <Indicator.Named {...report} beside="body" />}
      {indicated && !named && <Indicator.Unnamed {...report} />}
      {deleted && <Deleted.Item />}
      {children}
    </Grid.Grid>
  );
};
