// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger, type view } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Store } from "@synnaxlabs/lyra/store";
import { Access, Flux } from "@synnaxlabs/pluto";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { Tree } from "@/feature/range/tree";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

/**
 * A range that has run longer than a day, such as a campaign, holds many children, so
 * it lists them newest first. A shorter one shows its children, such as phases, on a
 * timeline.
 */
const defaultLayout = (range: ranger.Range, now: TimeStamp): view.RangeLayout => {
  const { start, end } = range.timeRange.makeValid();
  const ran = start.after(now)
    ? TimeSpan.ZERO
    : start.span(end.before(now) ? end : now);
  return ran.greaterThan(TimeSpan.DAY) ? "tree" : "timeline";
};

/** A tree shows the newest child first, and a timeline shows its lanes in order. */
const childOrder = (layout: view.RangeLayout): ranger.Order =>
  layout === "tree" ? Tree.ORDERS.newest : Tree.ORDERS.oldest;

const CHILD_LAYOUTS: view.RangeLayout[] = ["tree", "timeline"];

interface ChildrenProps {
  range: ranger.Range;
  /** Creates a child range. Omit it for a user who cannot create ranges. */
  onCreate?: () => void;
}

const Section = ({ range, onCreate }: ChildrenProps): ReactElement => {
  const openedAt = useNow(() => null);
  const [chosenLayout, setLayout] = useState<view.RangeLayout | null>(null);
  const layout = chosenLayout ?? defaultLayout(range, openedAt);
  const order = childOrder(layout);
  const list = Flux.useList((client) => client.ranges, {
    name: "ranges",
    query: Tree.childrenQuery(range.key, order),
    pageSize: 100,
  });
  const children = Store.useItems({
    keys: list.data,
    subscribe: list.subscribe,
    getItem: list.getItem,
  });
  const caretless = children.every((child) => !child.hasChildren);
  const [expanded, toggle] = Tree.useExpanded();
  const [selected, setSelected] = useState<ranger.Key[]>([]);
  const tree = Tree.use({ roots: list.data, expanded, order });
  const drop = Tree.useDropTarget(range.key);
  return (
    <RecordPage.Section
      {...drop}
      title="Child ranges"
      icon={<Icon.Range />}
      className={CSS.BE("range-overview", "children")}
      actions={
        <>
          <Tree.LayoutSelect
            value={layout}
            onChange={setLayout}
            layouts={CHILD_LAYOUTS}
          />
          {onCreate != null && (
            <RecordPage.AddButton tooltip="Create child range" onClick={onCreate} />
          )}
        </>
      }
    >
      <Select.Frame
        multiple
        data={tree.nodes.map((n) => n.key)}
        getItem={list.getItem}
        subscribe={list.subscribe}
        value={selected}
        onChange={setSelected}
        onFetchMore={list.more}
        virtual
        itemHeight={Tree.itemHeight(layout)}
      >
        <Tree.Layout
          layout={layout}
          nodes={tree.nodes}
          expanded={expanded}
          onExpand={toggle}
          more={tree.more}
          bounds={range.timeRange}
          caretless={caretless}
        />
      </Select.Frame>
    </RecordPage.Section>
  );
};

const Empty = ({ range, onCreate }: ChildrenProps): ReactElement | null => {
  const drop = Tree.useDropTarget(range.key);
  const canUpdate = Access.useUpdateGranted(ranger.TYPE_RESOURCE_ID);
  if (onCreate != null)
    return (
      <RecordPage.AddLine {...drop} onClick={onCreate}>
        Child range
      </RecordPage.AddLine>
    );
  if (!canUpdate) return null;
  return <RecordPage.EmptyLine {...drop}>No child ranges</RecordPage.EmptyLine>;
};

/**
 * The children of a range, or one line when it has none. A range dropped on either
 * becomes a child of the range, and one dropped on a child becomes a child of that
 * child. A user who can neither create nor update ranges sees no line.
 */
export const Children = ({ range, onCreate }: ChildrenProps): ReactElement => (
  <Tree.DropProvider>
    {range.hasChildren ? (
      <Section range={range} onCreate={onCreate} />
    ) : (
      <Empty range={range} onCreate={onCreate} />
    )}
  </Tree.DropProvider>
);
