// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { isComposing } from "@synnaxlabs/lyra/util";
import { Access, Color, Flux } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";
import { Label } from "@/platform/label";
import {
  ANY_RANGE,
  type Exception,
  MIN_KEEP,
  nameKeep,
  parseKeep,
} from "@/platform/retention/rule";

const B = "retention-rule";

const FOREVER = "forever";
const ABOVE = "above";

const keyOf = (keep?: TimeSpan): string => keep?.hash() ?? FOREVER;

const keepOf = (key: string): TimeSpan | undefined =>
  key === FOREVER ? undefined : new TimeSpan(BigInt(key));

const PRESETS: string[] = [
  ...[7, 30, 90, 180, 365, 730].map((days) => keyOf(TimeSpan.days(days))),
  FOREVER,
];

interface Entry {
  key: string;
  name: string;
}

/** Whether the text starts a word of the name, so "0 days" is not in "30 days". */
const startsWord = (name: string, text: string): boolean =>
  ` ${name.toLowerCase()}`.includes(` ${text}`);

const KeepItem = ({ itemKey, ...rest }: List.ItemRenderProps<string>): ReactElement => {
  const item = List.useItem<string, Entry>(itemKey);
  return (
    <Select.Item itemKey={itemKey} {...rest}>
      {item?.name}
    </Select.Item>
  );
};
const keepItem = Component.renderProp(KeepItem);

const KEEP_DIALOG_PROPS = { className: CSS.BE(B, "times") };

/** The option to follow the rule above. */
export interface AboveOption {
  /** Names the option without its time, which a search does not match. */
  name: string;
  /** How long the rule above keeps data. */
  keep?: TimeSpan;
  selected: boolean;
  onSelect: () => void;
}

/** Props for {@link KeepSelect}. A time that is undefined is forever. */
export interface KeepSelectProps {
  "aria-label": string;
  value?: TimeSpan;
  onChange: (keep?: TimeSpan) => void;
  nameOf: (keep?: TimeSpan) => string;
  /** Absent when no rule is above. */
  above?: AboveOption;
  disabled?: boolean;
  preview?: boolean;
}

/** Picks how long to keep data, from common times or a typed one. */
export const KeepSelect = ({
  "aria-label": ariaLabel,
  value,
  onChange,
  nameOf,
  above,
  disabled,
  preview,
}: KeepSelectProps): ReactElement => {
  const [term, setTerm] = useState("");
  const createEntry = (key: string): Entry => ({
    key,
    name:
      above != null && key === ABOVE
        ? `${above.name}: ${nameOf(above.keep).toLowerCase()}`
        : nameOf(keepOf(key)),
  });
  const text = term.trim().toLowerCase();
  const typed = parseKeep(text);
  const tooShort = typed?.lessThan(MIN_KEEP) === true;
  const valid = typed != null && !tooShort;
  const presets = PRESETS.filter((key) => startsWord(nameOf(keepOf(key)), text));
  const shown = [
    ...new Set([
      ...(valid ? [keyOf(typed)] : []),
      ...(above != null && startsWord(above.name, text) ? [ABOVE] : []),
      ...presets,
    ]),
  ];
  // A wrong time deletes data, so Enter picks only the typed time or the one time that
  // the text can mean. The name of the rule above can hold a time, such as "45 day
  // tests", so the text must start that option.
  let clear: string[] = [];
  if (valid) clear = [keyOf(typed)];
  else if (text !== "")
    clear = above?.name.toLowerCase().startsWith(text) ? [ABOVE, ...presets] : presets;
  const selected = above?.selected === true ? ABOVE : keyOf(value);
  const entries = new Map([selected, ...shown].map((key) => [key, createEntry(key)]));
  const getItem = List.createGetItem<string, Entry | undefined>(
    (key) => entries.get(key),
    (keys) => keys.map((key) => entries.get(key)),
  );
  return (
    <Select.Single<string, Entry | undefined>
      resourceName="time"
      value={selected}
      onChange={(key: string) => {
        if (key === ABOVE) above?.onSelect();
        else onChange(keepOf(key));
      }}
      data={shown}
      getItem={getItem}
      onSearch={setTerm}
      onVisibleChange={() => setTerm("")}
      virtual={false}
      initialHover={clear.length === 1 ? shown.indexOf(clear[0]) : -1}
      variant="floating"
      disabled={disabled}
      preview={preview}
      className={CSS.BE(B, "select")}
      triggerProps={{ "aria-label": ariaLabel }}
      dialogProps={KEEP_DIALOG_PROPS}
      footer={
        <Text.Text level="small" color={9} className={CSS.BE(B, "typed")}>
          {tooShort
            ? `The shortest time is ${nameKeep(MIN_KEEP)}.`
            : "Or type a time, such as 45 days"}
        </Text.Text>
      }
    >
      {keepItem}
    </Select.Single>
  );
};

interface RangesEntry extends Entry {
  color?: label.Label["color"];
}

const ANY_ENTRY: RangesEntry = { key: ANY_RANGE, name: "Any range" };

interface RangesIconProps {
  entry?: RangesEntry;
}

const RangesIcon = ({ entry }: RangesIconProps): ReactElement => {
  const resolve = Color.useResolve();
  if (entry?.color == null) return <Icon.Range />;
  return <Icon.Circle color={resolve(entry.color)} size="2.5em" />;
};

const RangesItem = ({
  itemKey,
  ...rest
}: List.ItemRenderProps<string>): ReactElement => {
  const item = List.useItem<string, RangesEntry>(itemKey);
  return (
    <Select.Item itemKey={itemKey} {...rest}>
      <RangesIcon entry={item} />
      {item?.name}
    </Select.Item>
  );
};
const rangesItem = Component.renderProp(RangesItem);

export interface RangesSelectProps {
  value: Exception["ranges"];
  onChange: (ranges: NonNullable<Exception["ranges"]>) => void;
  /** The ranges that the other exceptions are for, which cannot be picked again. */
  taken: ReadonlySet<Exception["ranges"]>;
  disabled?: boolean;
  preview?: boolean;
}

/** Picks the ranges of an exception: any range, or those with a label. */
export const RangesSelect = ({
  value,
  onChange,
  taken,
  disabled,
  preview,
}: RangesSelectProps): ReactElement => {
  const canCreate = Access.useCreateGranted(label.TYPE_RESOURCE_ID);
  const list = Flux.useList((client: Synnax) => client.labels, {
    name: "labels",
    query: {},
  });
  const [term, setTerm] = useState("");
  const text = term.trim().toLowerCase();
  const get = (key: string): RangesEntry | undefined =>
    key === ANY_RANGE ? ANY_ENTRY : list.getItem(key);
  const getItem = List.createGetItem<string, RangesEntry | undefined>(get, (keys) =>
    keys.map(get),
  );
  const keys = startsWord(ANY_ENTRY.name, text) ? [ANY_RANGE, ...list.data] : list.data;
  const shown = keys.filter((key) => !taken.has(key));
  // The labels answer the text late, and until then they are those of an older text.
  let search: "searching" | "answered" | "failed" = "searching";
  if (list.answered ? list.searchTerm === term : term === "") search = "answered";
  else if (list.variant === "error" || list.variant === "disabled") search = "failed";
  // Wrong ranges leave the data in the right ones to be deleted, so Enter picks only an
  // exact name or the only match. A match can be taken, and the search of the Core also
  // finds names that are only close to the text.
  const exact = keys.filter((key) => get(key)?.name.toLowerCase() === text);
  let clear = exact;
  if (exact.length === 0 && keys.length === 1)
    clear = keys.filter((key) => startsWord(get(key)?.name ?? "", text));
  let hover = -1;
  if (text !== "" && search === "answered")
    // With no option left, the first one is the button that creates a label.
    if (shown.length === 0) hover = 0;
    else if (clear.length === 1) hover = shown.indexOf(clear[0]);
  const [visible, setVisible] = useState(false);
  // A user who types a name and pushes Enter is faster than the search, so the Enter
  // waits for the labels of its text. A failed search ends the wait.
  const [entered, setEntered] = useState(false);
  const waiting = visible && text !== "" && search === "searching";
  useEffect(() => {
    if (!waiting) return;
    const handleKeyDown = (e: KeyboardEvent): void => {
      if (e.key !== "Enter" || isComposing(e)) return;
      if (e.target instanceof HTMLInputElement) setEntered(true);
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [waiting]);
  const create = Label.useCreate({ onCreate: onChange });
  useEffect(() => {
    if (!entered || waiting) return;
    setEntered(false);
    if (!visible || hover === -1) return;
    // The Enter does what it does on the highlighted option.
    if (shown.length > 0) onChange(shown[hover]);
    else if (canCreate) create(term.trim());
    else return;
    setVisible(false);
  }, [entered, waiting]);
  return (
    <Select.Single<string, RangesEntry | undefined>
      resourceName="label"
      value={value}
      onChange={onChange}
      data={shown}
      getItem={getItem}
      subscribe={list.subscribe}
      visible={visible}
      onVisibleChange={setVisible}
      onSearch={(next) => {
        setTerm(next);
        setEntered(false);
        list.search(next);
      }}
      onFetchMore={list.more}
      status={list.status}
      virtual={false}
      initialHover={hover}
      keysActive={search === "searching" ? false : undefined}
      variant="floating"
      disabled={disabled}
      preview={preview}
      className={CSS.BE(B, "select")}
      triggerProps={{
        "aria-label": "Ranges",
        renderIcon: (entry) => <RangesIcon entry={entry as RangesEntry | undefined} />,
      }}
      footer={canCreate ? <Label.CreateFooter onCreate={onChange} /> : undefined}
    >
      {rangesItem}
    </Select.Single>
  );
};
