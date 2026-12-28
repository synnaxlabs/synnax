// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/range/tree/Item.css";

import { type label, ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import type { position } from "@synnaxlabs/lyra/position";
import { Select } from "@synnaxlabs/lyra/select";
import { Tag } from "@synnaxlabs/lyra/tag";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Access, Color, Label as PLabel, Ranger } from "@synnaxlabs/pluto";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import type { CSSProperties, MouseEvent, ReactElement, ReactNode } from "react";

import { useNode } from "@/feature/range/tree/tree";
import { CSS } from "@/platform/css";
import { Label } from "@/platform/label";
import { Origin } from "@/platform/origin";
import { Range } from "@/platform/range";

const [HighlightContext, useHighlight] = context.create<string | undefined>({
  defaultValue: undefined,
  displayName: "Tree.HighlightContext",
});

const [CaretlessContext, useCaretless] = context.create<boolean>({
  defaultValue: false,
  displayName: "Tree.CaretlessContext",
});

export { CaretlessContext, HighlightContext };

interface CaretProps {
  range: ranger.Range;
  expanded: boolean;
  onExpand: (key: ranger.Key, expanded: boolean) => void;
}

const Caret = ({ range, expanded, onExpand }: CaretProps): ReactElement => {
  if (!range.hasChildren) return <span className={CSS.BE("range-item", "caret")} />;
  const handleClick = (e: MouseEvent) => {
    e.stopPropagation();
    onExpand(range.key, !expanded);
  };
  return (
    <Button.Button
      variant="text"
      size="tiny"
      textColor={8}
      className={CSS.cls(
        CSS.BE("range-item", "caret"),
        expanded && CSS.BEM("range-item", "caret", "expanded"),
      )}
      aria-label={expanded ? "Collapse" : "Expand"}
      aria-expanded={expanded}
      onClick={handleClick}
    >
      <Icon.Caret.Right />
    </Button.Button>
  );
};

const Path = ({ parent }: { parent: ranger.Key }): ReactElement | null => {
  const range = Ranger.useResult({ key: parent }).data;
  if (range == null) return null;
  return (
    <Text.Text
      level="small"
      color={8}
      overflow="fade"
      className={CSS.BE("range-item", "path")}
    >
      {range.name}
    </Text.Text>
  );
};

const stopPropagation = (e: MouseEvent) => e.stopPropagation();

interface FieldProps {
  className: string;
  children: ReactNode;
}

/** Holds a control in an item, so a click on it neither selects nor opens the item. */
const Field = ({ className, children }: FieldProps): ReactElement => (
  <span className={className} onClick={stopPropagation} onDoubleClick={stopPropagation}>
    {children}
  </span>
);

interface RangeProps {
  range: ranger.Range;
  /** Shows the value with no way to change it. */
  preview: boolean;
}

/** The color of a range. A range with no color shows its swatch on hover only. */
const Swatch = ({ range, preview }: RangeProps): ReactElement => {
  const { update } = Ranger.useSetColor();
  const { colors } = Theming.use();
  return (
    <Field className={CSS.BE("range-item", "swatch")}>
      {(!preview || range.color != null) && (
        <Color.Swatch
          variant="shadow"
          size="tiny"
          value={range.color}
          fallback={colors.gray.l8}
          reveal={range.color == null}
          onChange={preview ? undefined : (color) => update({ key: range.key, color })}
          onlyChangeOnBlur
          tooltip="Color"
          aria-label="Color"
        />
      )}
    </Field>
  );
};

/** The labels grow to the left, so their right edge holds the picker still. */
const RIGHT_EDGE: position.LocationPreference = {
  targetCorner: { x: "right" },
  dialogCorner: { x: "right" },
};

const LABELS: Tag.TagsProps["noun"] = { one: "label", other: "labels" };

/** The labels of a range. Clicking them opens the label picker. */
const Labels = ({ range, preview }: RangeProps): ReactElement | null => {
  const { update } = PLabel.useEditFor();
  const own = range.labels.filter((key) => !Origin.isKey(key));
  if (preview)
    return own.length === 0 ? null : (
      <span className={CSS.BE("range-item", "labels")}>
        <Tag.Tags variant="text" noun={LABELS} className={CSS.BE("range-item", "tags")}>
          <PLabel.Tags keys={own} size="tiny" />
        </Tag.Tags>
      </span>
    );
  const handleChange = (next: label.Key[]): void =>
    update({
      id: ranger.resourceID(range.key),
      added: next.filter((key) => !own.includes(key)),
      removed: own.filter((key) => !next.includes(key)),
    });
  return (
    <Field
      className={CSS.cls(
        CSS.BE("range-item", "labels"),
        CSS.BEM("range-item", "labels", "editable"),
      )}
    >
      <Label.SelectMultiple
        location={RIGHT_EDGE}
        value={own}
        onChange={handleChange}
        triggerProps={{
          variant: "shadow",
          size: "small",
          className: CSS.BE("range-item", "tags"),
          "aria-label": "Labels",
        }}
      />
    </Field>
  );
};

/** What the heading above an item leaves to say. */
export interface Heading {
  /** The day that the heading names, so the item shows only the time of that day. */
  day?: string;
  /** Whether the item names the Core that its range came from. */
  showCore?: boolean;
}

const NO_HEADING: Heading = {};

export const [HeadingContext, useHeading] = context.create<Heading>({
  defaultValue: NO_HEADING,
  displayName: "Range.Tree.HeadingContext",
});

/** The Core that a range came from. Absent where no other Core copies its data to. */
const From = ({ range }: { range: ranger.Range }): ReactElement | null => {
  const all = Origin.useAll();
  const { showCore = false } = useHeading();
  if (all.length === 0 || !showCore) return null;
  const key = Origin.ofRange(range);
  return (
    <Text.Text
      level="small"
      color={9}
      overflow="fade"
      className={CSS.BE("range-item", "core")}
    >
      {all.find((c) => c.key === key)?.name}
    </Text.Text>
  );
};

export interface LeadProps extends RangeProps {
  depth?: number;
  expanded?: boolean;
  /** Expands the range. Without it, the range shows no caret and no space for one. */
  onExpand?: (key: ranger.Key, expanded: boolean) => void;
  /** Shows the name of the parent after the name, for a range out of its tree. */
  showPath?: boolean;
}

/** The caret, color, and name of a range, shared by the list and the timeline. */
export const Lead = ({
  range,
  depth = 0,
  expanded = false,
  onExpand,
  showPath = false,
  preview,
}: LeadProps): ReactElement => {
  const { update: rename } = Ranger.useRename();
  const highlight = useHighlight();
  const caretless = useCaretless();
  return (
    <>
      <span
        className={CSS.BE("range-item", "indent")}
        style={{ "--console-range-depth": depth } as CSSProperties}
      />
      {onExpand != null && !caretless && (
        <Caret range={range} expanded={expanded} onExpand={onExpand} />
      )}
      <Swatch range={range} preview={preview} />
      <Flex.Box x align="center" gap="medium" className={CSS.BE("range-item", "name")}>
        <Text.MaybeEditable
          id={List.itemNameID(range.key)}
          value={range.name}
          overflow="fade"
          allowDoubleClick={false}
          highlight={highlight}
          onChange={preview ? undefined : (name) => rename({ key: range.key, name })}
        />
        {showPath && range.parent != null && <Path parent={range.parent} />}
      </Flex.Box>
    </>
  );
};

// The start on a narrow list: "18:00" today, "Nov 4" this year, "Nov 4, 2025" before.
const compactStart = (start: TimeStamp, now: TimeStamp): string => {
  if (Telem.Text.describeDay(start, now) === "Today")
    return Telem.Text.formatTime(start, TimeSpan.MINUTE);
  return Telem.Text.formatDate(start, now);
};

const startShown = (when: HTMLElement): boolean => {
  const start = when.querySelector(`.${CSS.BE("range-item", "start")}`);
  return start != null && getComputedStyle(start).display !== "none";
};

/** The start of a range and how long it ran, or how long it has run so far. */
export const When = ({ range }: { range: ranger.Range }): ReactElement => {
  const now = Ranger.useClock(range.timeRange);
  const { start, end } = range.timeRange.makeValid();
  const stage = Ranger.getStage(range.timeRange, now);
  const day = Telem.Text.describeDay(start, now);
  const full = `${day} ${Telem.Text.formatTime(start, TimeSpan.MINUTE)}`;
  let span: ReactElement;
  if (stage === "in_progress")
    span = (
      <Flex.Box
        x
        align="center"
        gap="small"
        className={CSS.BE("range-item", "span")}
        aria-label="Running"
      >
        <Icon.InProgress />
        <Telem.Text.TimeSpanSince level="small" format="semantic" color={10}>
          {start}
        </Telem.Text.TimeSpanSince>
      </Flex.Box>
    );
  else if (stage === "to_do")
    span = (
      <Flex.Box
        x
        align="center"
        gap="small"
        className={CSS.BE("range-item", "span")}
        aria-label="Planned"
      >
        <Icon.ToDo color={9} />
        <Text.Text level="small" color={9}>
          Planned
        </Text.Text>
      </Flex.Box>
    );
  else
    span = (
      <Text.Text
        level="small"
        color={8}
        variant="numeric"
        className={CSS.BE("range-item", "span")}
      >
        {start.span(end).toString("semantic")}
      </Text.Text>
    );
  const hasStart = Range.scheduled(range.timeRange);
  const { day: headingDay } = useHeading();
  const time = Telem.Text.formatTime(start, TimeSpan.MINUTE);
  return (
    // Once the start column hides, the cell shows the start on hover.
    <Tooltip.Dialog hide={(when) => !hasStart || startShown(when)}>
      {`Starts ${full}`}
      <Flex.Box
        x
        align="center"
        gap="small"
        role="group"
        aria-label="Time range"
        className={CSS.BE("range-item", "when")}
      >
        {/* A range with no start keeps the empty column, so the columns line up. */}
        <Text.Text
          level="small"
          color={9}
          variant="numeric"
          className={CSS.BE("range-item", "start")}
        >
          {hasStart && (
            <>
              <span className={CSS.BE("range-item", "start-full")}>
                {day === headingDay ? time : full}
              </span>
              <span className={CSS.BE("range-item", "start-compact")}>
                {compactStart(start, now)}
              </span>
            </>
          )}
        </Text.Text>
        {span}
      </Flex.Box>
    </Tooltip.Dialog>
  );
};

interface BaseProps
  extends List.ItemProps<ranger.Key>, Omit<LeadProps, "range" | "preview"> {}

/** A range as a row: its lead, labels, time, and favorite button. */
const Base = ({
  depth,
  expanded,
  onExpand,
  showPath,
  className,
  ...rest
}: BaseProps): ReactElement | null => {
  const { itemKey } = rest;
  const range = List.useItem<ranger.Key, ranger.Range>(itemKey);
  const preview = !Access.useUpdateGranted(ranger.resourceID(itemKey));
  const open = Range.useOpen();
  if (range == null) return null;
  return (
    <Select.Item<ranger.Key>
      {...rest}
      role="listitem"
      className={CSS.cls(CSS.B("range-item"), className)}
      aria-label={range.name}
      checkable
      onActivate={() => open(itemKey)}
    >
      <Lead
        range={range}
        depth={depth}
        expanded={expanded}
        onExpand={onExpand}
        showPath={showPath}
        preview={preview}
      />
      <Labels range={range} preview={preview} />
      <From range={range} />
      <When range={range} />
      <Range.FavoriteButton
        range={range}
        reveal
        size="small"
        className={CSS.BE("range-item", "favorite")}
      />
    </Select.Item>
  );
};

/** An item in a tree, at its depth, with a caret that opens its children. */
export const Item = (props: List.ItemProps<ranger.Key>): ReactElement => {
  const { depth, expanded, onExpand } = useNode(props.itemKey);
  return <Base {...props} depth={depth} expanded={expanded} onExpand={onExpand} />;
};

/** An item out of its tree, with the name of its parent. */
export const FlatItem = (props: List.ItemProps<ranger.Key>): ReactElement => (
  <Base {...props} showPath />
);
