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
import { Access, Color, Flux } from "@synnaxlabs/pluto";
import { TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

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
  name: string;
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
    name: above != null && key === ABOVE ? above.name : nameOf(keepOf(key)),
  });
  const text = term.trim().toLowerCase();
  const typed = parseKeep(text);
  const tooShort = typed?.lessThan(MIN_KEEP) === true;
  const valid = typed != null && !tooShort;
  // A match starts a word, so "0 days" does not find "30 days".
  const presets = (above == null ? PRESETS : [ABOVE, ...PRESETS])
    .map(createEntry)
    .filter(({ name }) => ` ${name.toLowerCase()}`.includes(` ${text}`));
  const shown = [
    ...new Set([...(valid ? [keyOf(typed)] : []), ...presets.map(({ key }) => key)]),
  ];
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
      // Enter picks the typed time, which comes first, or the only match. With more
      // matches, the user picks one, because a wrong time deletes data.
      initialHover={valid || (text !== "" && shown.length === 1) ? 0 : -1}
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
  const keys = "any range".includes(text) ? [ANY_RANGE, ...list.data] : list.data;
  return (
    <Select.Single<string, RangesEntry | undefined>
      resourceName="label"
      value={value}
      onChange={(key: string) => onChange(key)}
      data={keys.filter((key) => !taken.has(key))}
      getItem={getItem}
      subscribe={list.subscribe}
      onSearch={(next) => {
        setTerm(next);
        list.search(next);
      }}
      onFetchMore={list.more}
      status={list.status}
      virtual={false}
      initialHover={text === "" ? -1 : 0}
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
