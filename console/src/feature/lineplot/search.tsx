// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, lineplot, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Color, LinePlot } from "@synnaxlabs/pluto";
import type { color } from "@synnaxlabs/x";
import { type ReactElement, Suspense } from "react";

import { ContextMenu as LinePlotContextMenu } from "@/feature/lineplot/ContextMenu";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const ICON = <Icon.LinePlot />;

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(
    item,
    LinePlot.useRename(),
    "Line plot",
    String,
  );
  return [enter, beside, rename].filter((a) => a != null);
};

/** What tells two plots apart: the lines they draw, the ranges, and the project. */
const Fields = ({ plotKey }: { plotKey: lineplot.Key }): ReactElement => {
  const plot = LinePlot.use({ key: plotKey });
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

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <>
      <Search.Detail icon={ICON} title={item.name} aside="Line plot">
        <Suspense fallback={null}>
          <Fields plotKey={item.id.key} />
        </Suspense>
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <LinePlotContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
    />
  );
};

const ListItem = Search.createListItem({ icon: ICON, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { lineplot: ListItem };
