// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Color, LinePlot } from "@synnaxlabs/pluto";
import type { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ContextMenu } from "@/feature/lineplot/ContextMenu";
import { Search } from "@/platform/search";

const ICON = <Icon.LinePlot />;

/** What tells two plots apart: the lines they draw, the ranges, and the project. */
const Fields = ({ resourceKey }: { resourceKey: string }): ReactElement => {
  const plot = LinePlot.use({ key: resourceKey });
  const resolve = Color.useResolve();
  const ys =
    plot.lines.length > 0
      ? plot.lines.map((l) => l.yChannel)
      : lineplot.Y_AXIS_KEYS.flatMap((axis) => plot.channels[axis]);
  const colors = new Map<channel.Key, color.Color | undefined>(
    plot.lines.map((l) => [l.yChannel, resolve(l.color)]),
  );
  return (
    <Search.Fields
      fields={[
        {
          value:
            ys.length > 0 ? (
              <Search.ChannelList keys={ys} colors={colors} />
            ) : (
              <Search.Entry icon={<Icon.Channel />}>No channels</Search.Entry>
            ),
        },
        {
          value:
            plot.ranges.length > 0 ? <Search.RangeList refs={plot.ranges} /> : null,
        },
        {
          value:
            plot.project != null ? (
              <Search.ProjectName projectKey={plot.project} />
            ) : null,
        },
      ]}
    />
  );
};

const useGroup = (key: string) =>
  LinePlot.useResultMultiple({ keys: [key] }).data?.[0]?.group;

const ListItem = Search.createPanelListItem({
  icon: ICON,
  typeName: "Line plot",
  useRename: LinePlot.useRename,
  useGroup,
  Fields,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { lineplot: ListItem };
