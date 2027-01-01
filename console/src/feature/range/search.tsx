// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, lineplot, type resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Color, Ranger, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { ContextMenu as RangeContextMenu } from "@/feature/range/ContextMenu";
import { Card } from "@/feature/range/toolbar/card";
import { Tree } from "@/feature/range/tree";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Range } from "@/platform/range";
import { Search } from "@/platform/search";

// A result can outlive its range, so the open fails loudly instead of showing a tab for
// a range that is gone.
const useOpen = (): ((item: resource.Resource) => void) => {
  const client = Synnax.use();
  const open = Range.useOpen();
  const handleError = Status.useErrorHandler();
  return ({ id, name }) =>
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        open((await client.ranges.retrieve(id.key)).key);
      },
      { message: "Failed to select range", name },
    );
};

/**
 * Alt+Enter adds the range to the plot that has focus, or plots it on a new one. Like
 * the menu, it needs the grant to create a plot. Start is in the menu only.
 */
const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = useOpen();
  const [enter, beside] = Search.useOpenActions(item, open);
  const rename = Search.useRenameAction(item, Ranger.useRename(), "Range", String);
  const focused = Panel.useFocusedResource();
  const plot = Range.useAddToNewPlot();
  const addToPlot = Range.useAddToPlot();
  const canPlot = Access.useCreateGranted(lineplot.TYPE_RESOURCE_ID);
  let alt: Palette.Action | null = null;
  if (canPlot)
    alt =
      focused?.type === lineplot.TYPE_RESOURCE_ID.type
        ? {
            slot: "alt",
            label: "Add to plot",
            onClick: () => addToPlot(focused.key, [item.id.key]),
          }
        : { slot: "alt", label: "Plot", onClick: () => plot([item.id.key]) };
  return [enter, beside, alt, rename].filter((a) => a != null);
};

const Content = ({ item, ...rest }: Search.ContentProps): ReactElement => {
  const range = Ranger.useResult({ key: item.id.key }).data;
  const [color] = Color.useValues([range?.color]);
  return (
    <Search.Row {...rest} name={item.name} icon={<Icon.Range {...Icon.tint(color)} />}>
      {range != null && <Tree.When range={range} />}
    </Search.Row>
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const range = Ranger.useResult({ key: item.id.key }).data;
  const actions = useActions(item);
  return (
    <>
      {range == null ? (
        <Search.Detail icon={<Icon.Range />} title={item.name} aside="Range" />
      ) : (
        <Card.Card range={range} />
      )}
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: readonly Range.MenuItemKey[] = ["open", "plot", "rename"];

// The Plot item stays when Alt+Enter adds to the focused plot instead.
const REPLACED_OVER_PLOT: readonly Range.MenuItemKey[] = ["open", "rename"];

const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  const focused = Panel.useFocusedResource();
  return (
    <RangeContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={
        focused?.type === lineplot.TYPE_RESOURCE_ID.type
          ? REPLACED_OVER_PLOT
          : REPLACED_ITEMS
      }
    />
  );
};

const ListItem = Search.createListItem({
  useOnSelect: useOpen,
  Content,
  Pane,
  ContextMenu,
});

export const SEARCH_LIST_ITEMS: Search.ListItems = { range: ListItem };
