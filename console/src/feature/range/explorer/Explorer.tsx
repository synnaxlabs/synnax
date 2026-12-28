// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/explorer/Explorer.css";

import { ranger, view } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { useClock, useDebouncedCallback, useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Store } from "@synnaxlabs/lyra/store";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Ranger } from "@synnaxlabs/pluto";
import { binary, location, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { TAB_TYPE } from "@/feature/range/explorer/external";
import { Filter } from "@/feature/range/explorer/filter";
import { MATCH_LIMIT, useSearchTree } from "@/feature/range/explorer/searchTree";
import { Sections } from "@/feature/range/explorer/sections";
import { Time } from "@/feature/range/explorer/time";
import { Tree } from "@/feature/range/tree";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Origin } from "@/platform/origin";
import type { Panel } from "@/platform/panel";
import { Range } from "@/platform/range";
import { View } from "@/platform/view";
import { Session } from "@/session";

interface SortSelectProps {
  value: view.RangeSort;
  onChange: (value: view.RangeSort) => void;
  preview: boolean;
}

interface SortInfo {
  name: string;
  icon: Icon.ReactElement;
}

const SORTS: Record<view.RangeSort, SortInfo> = {
  newest: { name: "Newest first", icon: <Icon.Arrow.Down /> },
  oldest: { name: "Oldest first", icon: <Icon.Arrow.Up /> },
  name: { name: "Name", icon: <Icon.Text /> },
};

const SORT_NAME_CLASS = CSS.BE("range-explorer", "sort-name");

const SortSelect = ({ value, onChange, preview }: SortSelectProps): ReactElement => (
  <Select.Simple<view.RangeSort>
    resourceName="order"
    searchHidden
    value={value}
    onChange={onChange}
    preview={preview}
    className={CSS.BE("range-explorer", "sort")}
    triggerProps={{
      variant: "text",
      size: "medium",
      hideCaret: true,
      textColor: 9,
      className: CSS.BE("range-explorer", "sort-trigger"),
      tooltip: SORTS[value].name,
      tooltipLocation: "bottom",
      hideTooltip: View.textShown(SORT_NAME_CLASS),
    }}
  >
    {view.RANGE_SORTS.map((sort) => (
      <Select.Item<view.RangeSort>
        key={sort}
        itemKey={sort}
        // A narrow toolbar hides the name in the trigger, and the menu keeps it.
        label={
          <>
            {SORTS[sort].icon}
            <span className={SORT_NAME_CLASS}>{SORTS[sort].name}</span>
          </>
        }
      >
        {SORTS[sort].icon}
        {SORTS[sort].name}
      </Select.Item>
    ))}
  </Select.Simple>
);

const NoRanges = (): ReactElement => {
  const openCreate = Range.useCreateModal();
  const canCreate = Access.useCreateGranted(ranger.TYPE_RESOURCE_ID);
  return (
    <Empty.Action
      message="No ranges match"
      action={canCreate ? "Create range" : undefined}
      onClick={() => void openCreate()}
    />
  );
};

const NO_RANGES = <NoRanges />;

const LAYOUTS: view.RangeLayout[] = ["tree", "list", "timeline"];

const SEARCH_DEBOUNCE = TimeSpan.milliseconds(100);

const NO_MORE = (): void => {};

const NO_KEYS: ranger.Key[] = [];

const NO_CHOICES: Sections.Choices = { open: new Map(), all: new Set() };

/** @returns whether a tree shows only the first matches, so that it holds still. */
const isCapped = (
  term: string,
  where: ranger.Where | undefined,
  flat: boolean,
): boolean => (term !== "" || where != null) && !flat;

const Internal = (): ReactElement => {
  const { editable } = View.useContext();
  const { term: searchTerm } = View.useSearch();
  const initial = View.useInitialView("range");
  const [where, setWhere] = useState(initial.where);
  // The Core reads stages and recent spans at the time of a read, so the list reads at
  // a held instant and reads again when a range it holds could cross the filter.
  const clock = useClock();
  const [at, setAt] = useState(clock);
  const pinned = where == null ? undefined : Time.pin(where, at);
  // The term that the list reads. The query follows it, so the list never reads a
  // search page without the term, or the term without a search page.
  const [term, setTerm] = useState("");
  const [sort, setSort] = View.useField("range", "sort");
  const [storedLayout, setLayout] = View.useField("range", "layout");
  const isPrototype = Origin.usePrototype();
  const cores = Origin.useCores();
  const self = Session.Core.useSelectSelected()?.name ?? "This Core";
  const [grouping, setGrouping] = Sections.useGrouping();
  const sectioned = isPrototype && cores.length > 0;
  const layout = sectioned ? "tree" : storedLayout;
  const flat = layout === "list";
  const searching = isCapped(term, where, flat);
  const scoped: ranger.Where | undefined =
    flat || searching
      ? pinned
      : pinned == null
        ? { nested: false }
        : { and: [pinned, { nested: false }] };
  const root = Flux.useList((client) => client.ranges, {
    name: "ranges",
    query: { where: scoped, order: Tree.ORDERS[sort] },
    initialSize: searching ? MATCH_LIMIT + 1 : sectioned ? MATCH_LIMIT : undefined,
    eager: searching || sectioned,
    searchDebounce: 0,
  });
  const held = Store.useItems({
    keys: root.data,
    subscribe: root.subscribe,
    getItem: root.getItem,
  });
  const upcoming = Ranger.useNextRanges(where, at);
  const crossing = Ranger.nextCrossing(where, [...held, ...upcoming], at);
  const now = useNow(() => crossing);
  if (crossing != null && !now.before(crossing)) setAt(now);
  const handleSearch = useDebouncedCallback(
    (next: string) => {
      setTerm(next);
      root.search(next);
    },
    SEARCH_DEBOUNCE,
    [root.search],
  );
  // The list shows its last answer until a new search lands, so the tree follows the
  // term that the shown ranges answer.
  const capped = isCapped(root.searchTerm, where, flat);
  const search = useSearchTree({
    matches: capped ? root.getItem(root.data.slice(0, MATCH_LIMIT)) : null,
    scope: `${root.searchTerm}\n${binary.JSON_CODEC.encodeString(where ?? null)}`,
    order: Tree.ORDERS[sort],
    getItem: root.getItem,
    subscribe: root.subscribe,
  });
  const [expanded, toggle] = Tree.useExpanded();
  const [choices, setChoices] = useState<Sections.Choices>(NO_CHOICES);
  const roots = capped ? search.roots : root.data;
  const today = useNow((now) => Telem.Text.nextMidnight(now));
  const found = sectioned ? root.getItem(roots) : [];
  let sections: Sections.Section[] = [];
  if (sectioned)
    sections =
      grouping === "day"
        ? Sections.byDay(found, today, choices)
        : Sections.byCore(found, cores, self, choices);
  const shownRoots = sectioned ? Sections.rootsOf(sections) : undefined;
  const tree = Tree.use(
    capped
      ? {
          roots: shownRoots ?? search.roots,
          expanded: search.expanded,
          fixed: search.fixed,
          order: Tree.ORDERS[sort],
        }
      : {
          roots: shownRoots ?? root.data,
          expanded: flat ? NO_KEYS : expanded,
          order: Tree.ORDERS[sort],
        },
  );
  const data = sectioned
    ? Sections.entriesOf(sections, tree.nodes)
    : tree.nodes.map((n) => n.key);
  const days = Sections.daysOf(sections, tree.nodes);
  const handleOpenChange = (key: string, open: boolean) =>
    setChoices((prev) => ({ ...prev, open: new Map(prev.open).set(key, open) }));
  const showAll = (key: string) =>
    setChoices((prev) => ({ ...prev, all: new Set(prev.all).add(key) }));
  const renderSectioned: List.ItemRenderProp<ranger.Key> = (props) => {
    const { itemKey, translate } = props;
    if (Sections.isRangeKey(itemKey))
      return (
        <Tree.HeadingContext
          key={itemKey}
          value={{ day: days.get(itemKey), showCore: grouping === "day" }}
        >
          {Tree.treeItem(props)}
        </Tree.HeadingContext>
      );
    const section = sections.find(({ key }) => key === Sections.sectionOf(itemKey));
    if (section == null) return null;
    const shared = { section, translate };
    if (Sections.isMoreKey(itemKey))
      return (
        <Sections.More key={itemKey} {...shared} onClick={() => showAll(section.key)} />
      );
    if (section.core == null)
      return (
        <Sections.DayHeading
          key={itemKey}
          {...shared}
          onOpenChange={handleOpenChange}
        />
      );
    return (
      <Sections.CoreHeading
        key={itemKey}
        {...shared}
        core={section.core}
        onOpenChange={handleOpenChange}
      />
    );
  };
  const openCreate = Range.useCreateModal();
  const canCreate = Access.useCreateGranted(ranger.TYPE_RESOURCE_ID);
  const answered = capped ? search.answered : root.answered;
  let emptyContent: ReactElement | null = answered ? NO_RANGES : null;
  if (capped && search.error != null)
    emptyContent = (
      <Status.Summary
        className={CSS.BE("range-explorer", "message")}
        variant="error"
        message="Failed to search ranges"
        description={search.error}
      />
    );
  const footer = capped && root.data.length > MATCH_LIMIT && (
    <Text.Text level="small" color={9} className={CSS.BE("range-explorer", "more")}>
      Showing the first {MATCH_LIMIT} matches.{" "}
      {root.searchTerm === ""
        ? "Add a filter to narrow them."
        : "Type more to narrow the search."}
    </Text.Text>
  );
  return (
    <View.Form
      type="range"
      data={data}
      isSelectable={sectioned ? Sections.isRangeKey : undefined}
      getItem={root.getItem}
      subscribe={root.subscribe}
      answered={answered}
      // A search in a tree reads its first page only.
      more={searching ? NO_MORE : root.more}
      search={handleSearch}
      onWhereChange={(next: ranger.Where | undefined) => {
        setWhere(next);
        setAt(clock());
      }}
      itemHeight={Tree.itemHeight(layout)}
    >
      <View.Toolbar properties={Filter.PROPERTIES}>
        {searchTerm === "" && !sectioned && (
          <SortSelect value={sort} onChange={setSort} preview={!editable} />
        )}
        {sectioned && (
          <View.GroupingSelect
            value={grouping}
            onChange={setGrouping}
            groupings={Sections.GROUPINGS}
            preview={!editable}
          />
        )}
        {!sectioned && (
          <Tree.LayoutSelect
            value={layout}
            onChange={setLayout}
            layouts={LAYOUTS}
            size="medium"
            preview={!editable}
          />
        )}
        {canCreate && (
          <Button.Button
            variant="outlined"
            size="medium"
            tooltip="Create range"
            tooltipLocation={location.BOTTOM_LEFT}
            onClick={() => void openCreate()}
          >
            <Icon.Add />
          </Button.Button>
        )}
      </View.Toolbar>
      {sectioned && grouping === "day" && <Sections.CoreBar cores={cores} />}
      <Tree.Layout
        layout={layout}
        nodes={tree.nodes}
        expanded={capped ? search.expanded : expanded}
        onExpand={capped ? search.onExpand : toggle}
        more={tree.more}
        emptyContent={emptyContent}
        highlight={root.searchTerm === "" ? undefined : root.searchTerm}
        footer={footer}
      >
        {sectioned ? renderSectioned : undefined}
      </Tree.Layout>
      <DeselectDeleted />
    </View.Form>
  );
};

const DeselectDeleted = (): null => {
  Ranger.useDeleteSynchronizer(View.useDeselect());
  return null;
};

export const Explorer: Panel.Content = () => (
  <View.Frame resourceType="range" icon="Range" tabType={TAB_TYPE}>
    <Internal />
  </View.Frame>
);
