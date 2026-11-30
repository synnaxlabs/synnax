// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/kafka/task/Discover.css";

import { type icd, type kafka, status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import {
  array,
  compare,
  id,
  json,
  payload,
  search,
  TimeSpan,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactNode, useEffect, useRef, useState } from "react";

import type { Device } from "@/feature/kafka/device";
import {
  blockOf,
  carriedFields,
  defaultPicks,
  type FieldDefaults,
  freeShapes,
  groupsOf,
  type Inputs,
  isExtendable,
  isKindReusable,
  isReusable,
  kindsOf,
  type Picks,
  type Reads,
  sourceKey,
  takenPointers,
  type Target,
} from "@/feature/kafka/task/additions";
import {
  editsOf,
  findProblem,
  type Plan,
  type TopicPick,
} from "@/feature/kafka/task/plan";
import { browseTopics, sampleTopic } from "@/feature/kafka/task/scan";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";
import { Modals } from "@/platform/modals";

/** How the dialog picks topics, and the words for what a pick adds. */
export interface Kind {
  /** Names the dialog. */
  title: string;
  /** Says what a pick becomes, under the title of the pane. */
  hint: string;
  /** Names what one pick adds, such as "field". */
  noun: string;
  /** Starts the side action that adds a topic by name, such as "Read". */
  verb: string;
  /**
   * Each pick is a whole topic. It sends the shape of the most records of the topic, or
   * a message that a field under the topics picks.
   */
  whole?: boolean;
}

export interface Params {
  device: Device.Device;
  /** The topic that the dialog shows first, or "" for the first that holds records. */
  topic: string;
  /** The names of the topics that the task holds now. */
  topics: string[];
  /** What the task reads now from a topic, by its name. Absent, it reads nothing. */
  reads?: (topic: string) => Reads;
  /** Names the Kafka key of a record, such as "Any key" for the empty key. */
  label: (recordKey: string) => string;
  /** The forms of the ICDs whose messages picks can read or send. */
  formats?: ICD.Formats;
  /** The ICD that the most records or targets of the task use. */
  home?: icd.Key;
  /** Set, turns off the add while a pick needs a new message, and says why. */
  addDisabledReason?: string;
  /**
   * @returns what an add of the picks of topics puts in the ICDs and the task, as the
   * add plans it. Absent, the panes say what the ICDs fit.
   * @param holders - The ICDs that no form opens, whose messages the picks can read.
   * @param record - The topic that gets an empty record, if any.
   */
  plan?: (topics: TopicPick[], holders: icd.ICD[], record?: string) => Plan;
}

/** A held message of an ICD, and how it fits a shape. */
export interface HeldFit extends ICD.Reuse.Fit {
  icd: icd.Key;
}

/** A topic picked whole. */
export interface WholePick {
  topic: string;
  /** The shape of the most records of a sample of the topic, or null for none. */
  shape: json.Shape | null;
  /** The held message that the topic sends. Absent, it sends a new message. */
  fit?: HeldFit;
}

/** A message of an ICD. */
export interface Format {
  icd: icd.Key;
  message: icd.Message;
}

/** What the dialog adds. */
export interface Result {
  /** The fields picked from topics. */
  topics: TopicPick[];
  /** The topic that gets a record of any key with no fields, or null for none. */
  record: string | null;
  /** The topics picked whole. */
  whole: WholePick[];
  /** The message that each topic picked whole sends, or null for one from its shape. */
  format: Format | null;
  /** The ICDs that no form opens, whose messages the picks can read. */
  holders: icd.ICD[];
}

const FRAME = "records";

const FORMAT_HELP = "Optional. A topic with no format gets one from its records.";

const NO_READS: Reads = { messages: new Map(), jsonless: new Set(), icds: new Map() };

const readNothing = (): Reads => NO_READS;

const NO_FORMATS: ICD.Formats = new Map();

const ANY_KEY: ICD.Picker.Lock = { checked: true, label: "Any key" };

const SEARCHING = "Finding messages";

const NOT_EXTENDABLE: ICD.Picker.Lock = { checked: false, label: "No JSON message" };

const FORMAT_NAMES: Record<kafka.Format, string> = {
  json: "JSON",
  schema_registry: "Schema Registry",
  text: "Text",
  binary: "Binary",
};

interface Listing extends kafka.BrowseResult {
  /** Names the browse, so each one opens a fresh tree. */
  key: string;
  /** When the browse answered. */
  listedAt: TimeStamp;
}

/** A topic of the list: one that the cluster lists, or one that it does not. */
interface Entry {
  name: string;
  /** What the browse says of the topic. Null for a topic that it did not list. */
  listed: kafka.Topic | null;
}

type Sample =
  | { variant: "loading" }
  | { variant: "success"; data: kafka.SampledTopic }
  | { variant: "error"; status: status.Status };

const NO_TOPICS: kafka.Topic[] = [];

const UNREADABLE = "The cluster does not let Synnax read this topic.";

const NO_RECORDS = "The topic holds no records.";

const NO_JSON_RECORDS = "The topic holds no JSON records.";

const ADD_EMPTY = "Add an empty record to set its fields by hand.";

const NO_FIELDS = "Its target gets a message with no fields.";

/** @returns the value at a JSON pointer of a document, or undefined for none. */
const valueAt = (doc: unknown, pointer: string): unknown => {
  let value = doc;
  for (const token of json.parsePointer(pointer)) {
    if (value == null || typeof value !== "object") return undefined;
    value = (value as Record<string, unknown>)[token];
  }
  return value;
};

const parse = (payload: string): unknown => {
  try {
    return JSON.parse(payload);
  } catch {
    // The payload holds only the start of a value longer than 16 KiB.
    return undefined;
  }
};

/**
 * @returns the parsed JSON records of a shape, newest first: the records of its keys
 * that hold its present field, if it has one.
 */
const newestFirst = (sample: kafka.SampledTopic, shape: json.Shape): unknown[] => {
  const present = shape.present == null ? undefined : shape.fields[shape.present];
  return sample.records
    .filter(({ key, format }) => format === "json" && shape.sources.includes(key))
    .sort((a, b) => Number(b.time.valueOf() - a.time.valueOf()))
    .map(({ payload }) => parse(payload))
    .filter((doc) => present == null || valueAt(doc, present.pointer) !== undefined);
};

/** @returns the value of a field in the newest record that holds it. */
const newestValue = (records: unknown[], pointer: string): unknown => {
  for (const record of records) {
    const value = valueAt(record, pointer);
    if (value !== undefined) return value;
  }
  return undefined;
};

const show = (value: unknown): string | null => {
  if (value === undefined) return null;
  return typeof value === "string" ? value : JSON.stringify(value);
};

/**
 * @returns the messages that the device stores channels for at the keys of shapes, the
 * shapes of a sample of topic.
 */
const storedAt = (
  topic: string,
  shapes: json.Shape[],
  device: Device.Device,
): icd.MessageKey[] =>
  unique.unique(
    shapes
      .flatMap(({ sources }) => sources)
      .flatMap((k) =>
        ICD.Stored.messagesAt(device.properties.read, sourceKey(topic, k)),
      ),
  );

/** A message that the new records of a free shape can read. */
interface Option {
  icd: icd.Key;
  /** The name of the ICD. */
  name: string;
  fit: ICD.Reuse.Fit;
}

/** The held messages that the records of a shape can read or send. */
interface Fits {
  /** Best first. */
  options: Option[];
  /** The option that fits best. Absent when none fits, or when two tie. */
  best?: Option;
  /** The count of options that tie for best. */
  tied: number;
}

/** The messages of one ICD that the records of a shape can read for its kind. */
interface KindFits extends Fits {
  icd: icd.Key;
}

/** The ICD messages that the new records of a sampled topic read. */
interface Found extends ICD.Reuse.Result {
  /**
   * The messages that each free shape can read, by position: those of the ICD of the
   * reading, else of each ICD that ties for it, best first in each ICD.
   */
  options: Option[][];
  /**
   * The messages that the records of each shape can read for its kind, by shape key:
   * those of each ICD whose records read no message of the shape.
   */
  kinds: Map<string, KindFits[]>;
}

/**
 * The message that the user chose for the new records of each free shape of a topic, by
 * shape key, latest last. Null chooses a new message.
 */
type Choices = Map<string, icd.MessageKey | null>;

const NO_CHOICES: Choices = new Map();

const NO_SHAPES = new Set<string>();

/** The value of the message select that chooses a new message. */
const NEW_MESSAGE = "new";

/** @returns the ICD messages that the new records of a sampled topic read. */
const findReading = (
  topic: string,
  sample: kafka.SampledTopic,
  reads: Reads,
  device: Device.Device,
  icds: Pick<icd.ICD, "key" | "name" | "messages">[],
  home?: icd.Key,
): Found => {
  const shapes = freeShapes(sample.shapes, reads);
  const source = {
    shapes: shapes.map((shape) => ICD.Reuse.shapeOf(shape, newestFirst(sample, shape))),
    stored: new Set(storedAt(topic, shapes, device)),
  };
  const found = ICD.Reuse.find(source, icds, home);
  const keys =
    found.reading == null
      ? found.candidates.map(({ icd: k }) => k)
      : [found.reading.icd];
  const listed = icds.filter(({ key }) => keys.includes(key));
  const options = shapes.map((shape, i) =>
    listed.flatMap(({ key, name, messages }) =>
      ICD.Reuse.fitsOf(source.shapes[i], messages, source.stored)
        .filter(({ message }) => isReusable(shape, ICD.jsonFields(message)))
        .map((fit) => ({ icd: key, name, fit })),
    ),
  );
  const kinds = new Map(
    sample.shapes.flatMap((shape): [string, KindFits[]][] => {
      // The select of a shape with a key of no record picks for its new records.
      if (shapes.includes(shape) || !isExtendable(shape, reads)) return [];
      const unread = kindsOf(shape, reads);
      if (unread.length === 0) return [];
      const one: ICD.Reuse.Source = {
        shapes: [ICD.Reuse.shapeOf(shape, newestFirst(sample, shape))],
        stored: new Set(storedAt(topic, [shape], device)),
      };
      const reusable = ({ message }: ICD.Reuse.Fit) =>
        isReusable(shape, ICD.jsonFields(message));
      const fits = unread.map((key): KindFits => {
        const held = icds.find((ic) => ic.key === key);
        if (held == null) throw new Error(`No open ICD has the key ${key}`);
        const messages = held.messages.filter((m) =>
          isKindReusable(shape, m, key, sample.shapes, reads),
        );
        const optionOf = (fit: ICD.Reuse.Fit): Option => ({
          icd: key,
          name: held.name,
          fit,
        });
        const { reading, candidates } = ICD.Reuse.find(one, [{ ...held, messages }]);
        const best = reading?.fits[0];
        return {
          icd: key,
          options: ICD.Reuse.fitsOf(one.shapes[0], messages, one.stored)
            .filter(reusable)
            .map(optionOf),
          ...(best != null && reusable(best) ? { best: optionOf(best) } : {}),
          tied: (candidates.at(0)?.fits[0] ?? []).filter(reusable).length,
        };
      });
      return [[json.shapeKey(shape), fits]];
    }),
  );
  return { ...found, options, kinds };
};

const NO_STORED: ReadonlySet<icd.MessageKey> = new Set();

/**
 * @returns the held messages that a topic picked whole can send for shape: those of the
 * ICD that fits it best, else of each ICD that ties for it, best first in each ICD. A
 * message that lacks a field of shape fits only when the user can edit its ICD.
 */
const findWhole = (
  sample: kafka.SampledTopic,
  shape: json.Shape,
  icds: Pick<icd.ICD, "key" | "name" | "messages">[],
  editable: (key: icd.Key) => boolean,
  home?: icd.Key,
): Fits => {
  // A target sends one shape, so its message needs no rule that tells shapes apart.
  const sent = {
    ...ICD.Reuse.shapeOf(shape, newestFirst(sample, shape)),
    present: undefined,
  };
  const source = { shapes: [sent], stored: NO_STORED };
  const { reading, candidates } = ICD.Reuse.find(source, icds, home);
  const keys = reading == null ? candidates.map(({ icd: k }) => k) : [reading.icd];
  const options = icds
    .filter(({ key }) => keys.includes(key))
    .flatMap(({ key, name, messages }) =>
      ICD.Reuse.fitsOf(sent, messages, NO_STORED)
        .filter(({ missing }) => missing.length === 0 || editable(key))
        .map((fit) => ({ icd: key, name, fit })),
    );
  const best = reading?.fits[0];
  const tied = candidates
    .filter(({ icd: k }) => keys.includes(k))
    .flatMap(({ fits }) => fits[0] ?? []).length;
  return {
    options,
    best:
      best == null
        ? undefined
        : options.find(({ fit }) => fit.message.key === best.message.key),
    tied,
  };
};

/** @returns the option that choice picks, else the best. A null choice picks none. */
const chosenOf = (
  { options, best }: Fits,
  choice: icd.MessageKey | null | undefined,
): Option | undefined =>
  choice === null
    ? undefined
    : (options.find(({ fit }) => fit.message.key === choice) ?? best);

/**
 * @returns the target of the kind of a shape in the ICD of fits: the message that the
 * shape chose there, else the best fit. A null choice, or no best fit, makes a new
 * message.
 */
const kindTarget = (
  fits: KindFits,
  choice: icd.MessageKey | null | undefined,
): Target => {
  const option = chosenOf(fits, choice);
  return option == null ? { icd: fits.icd } : { icd: fits.icd, fit: option.fit };
};

/** What the new records of a free shape read, as the choices of its topic decide. */
interface Resolved {
  /** The ICD of the group of the shape. Absent, the ICD that the most records read. */
  icd?: icd.Key;
  /** The message that the shape reads. Absent, a new message in icd. */
  option?: Option;
  /** The position of the shape whose choice moved the group off this shape's choice. */
  movedWith?: number;
}

/**
 * @returns what the new records of each free shape read, by position. Shapes that share
 * a key with no record form a group that reads one ICD: that of the message that a
 * shape of the group chose last. Else it reads the ICD of the reading, or on a tie the
 * ICD of the message that a shape of the topic chose last. A shape with no choice in
 * that ICD reads the message that fits it best there, unless two tie.
 * @param groups - The group of each free shape, by position.
 */
const resolve = (
  found: Found,
  free: json.Shape[],
  groups: number[],
  choices: Choices,
): Resolved[] => {
  const order = [...choices.keys()];
  const chosen = free
    .flatMap((shape, i) => {
      const key = json.shapeKey(shape);
      const choice = choices.get(key);
      const option = found.options[i].find(({ fit }) => fit.message.key === choice);
      return option == null ? [] : [{ i, option, at: order.indexOf(key) }];
    })
    .sort((a, b) => b.at - a.at);
  const resolved = found.reading?.icd ?? chosen.at(0)?.option.icd;
  return free.map((shape, i): Resolved => {
    const setter = chosen.find((c) => groups[c.i] === groups[i]);
    const icdKey = setter?.option.icd ?? resolved;
    if (choices.get(json.shapeKey(shape)) === null) return { icd: icdKey };
    const own = chosen.find((c) => c.i === i);
    if (own != null && own.option.icd === icdKey)
      return { icd: icdKey, option: own.option };
    const next: Resolved = { icd: icdKey };
    if (own != null && setter != null) next.movedWith = setter.i;
    const candidate = found.candidates.find(({ icd: k }) => k === icdKey);
    const fits = candidate?.fits[i] ?? [];
    if (
      candidate != null &&
      fits.length === 1 &&
      isReusable(shape, ICD.jsonFields(fits[0].message))
    )
      next.option = { icd: candidate.icd, name: candidate.name, fit: fits[0] };
    return next;
  });
};

/**
 * @returns the target of each free shape, by position, or nothing when each gets a new
 * message in the ICD that the most records read.
 */
const targetsOf = (
  found: Found,
  free: json.Shape[],
  resolved: Resolved[],
  picks: Picks,
): (Target | undefined)[] | undefined => {
  const picked = (i: number) => (picks.get(json.shapeKey(free[i]))?.size ?? 0) > 0;
  // With no tie, a topic reads the ICD of its reading only for a reused message.
  if (
    found.reading != null &&
    !resolved.some(({ option }, i) => option != null && picked(i))
  )
    return undefined;
  return resolved.map(({ icd: k, option }) =>
    k == null ? undefined : { icd: k, ...(option == null ? {} : { fit: option.fit }) },
  );
};

/**
 * @returns the count of messages of icdKey that tie for the new records of a shape, or
 * of each ICD that ties for none, when two or more do. i is the position of the shape
 * in the free shapes of its sample.
 */
const tieNote = (
  { candidates }: Found,
  shape: json.Shape,
  i: number,
  icdKey: icd.Key | undefined,
): string | undefined => {
  const tied = candidates
    .filter(({ icd: k }) => icdKey == null || k === icdKey)
    .flatMap(({ fits }) => fits[i] ?? [])
    .filter(({ message }) => isReusable(shape, ICD.jsonFields(message))).length;
  return fitsNote(tied);
};

/** @returns a note on a shape that n messages fit equally, when two or more do. */
const fitsNote = (n: number): string | undefined =>
  n < 2 ? undefined : `Fits ${n} messages`;

/**
 * @returns defaults with the text of the Default input of the field at pointer of a
 * shape of topic. Empty text drops it.
 */
const withDefault = (
  defaults: Map<string, FieldDefaults>,
  topic: string,
  shape: string,
  pointer: string,
  text: string,
): Map<string, FieldDefaults> => {
  const ofShape = new Map(defaults.get(topic)?.get(shape));
  if (text === "") ofShape.delete(pointer);
  else ofShape.set(pointer, text);
  const ofTopic: FieldDefaults = new Map(defaults.get(topic));
  ofTopic.set(shape, ofShape);
  return new Map(defaults).set(topic, ofTopic);
};

const NO_DEFAULTS: FieldDefaults = new Map();

/** A request to focus the Default input of the field at pointer of a shape of topic. */
interface Focus {
  topic: string;
  shape: string;
  pointer: string;
  /** Counts the requests, so each new one focuses the input again. */
  request: number;
}

/** A partition that the browse could not measure can hide records. */
const holdsRecords = ({ records, error }: kafka.Topic): boolean =>
  records > 0 || error !== "";

const sampleable = ({ listed }: Entry): boolean =>
  listed == null || (listed.readable && holdsRecords(listed));

const formatRate = (rate: number): string =>
  `${rate >= 10 ? Math.round(rate) : rate.toFixed(1)}/s`;

const formatNewest = (newest: TimeStamp, listedAt: TimeStamp): string => {
  const span = listedAt.span(newest);
  if (span.lessThan(TimeSpan.SECOND)) return "newest just now";
  return `newest ${span.toString("semantic")} ago`;
};

/**
 * @returns the partitions, rate, format, and newest record of a topic, as of the time
 * that the browse answered.
 */
const describeTopic = (t: kafka.Topic, listedAt: TimeStamp): string =>
  [
    pluralize("partition", t.partitions, true),
    formatRate(t.rate),
    t.format == null ? null : FORMAT_NAMES[t.format],
    t.compacted ? "compacted" : null,
    t.newest.equals(TimeStamp.ZERO) ? null : formatNewest(t.newest, listedAt),
  ]
    .filter((part) => part != null)
    .join(" · ");

/** @returns the fields that a click on a topic picks, by shape. */
const defaultsOf = (shapes: json.Shape[], reads: Reads): Picks =>
  new Map(
    shapes
      .map((shape): [string, Set<string>] => [
        json.shapeKey(shape),
        defaultPicks(shape, reads),
      ])
      .filter(([, pointers]) => pointers.size > 0),
  );

const countOf = (picks: Picks | undefined): number =>
  picks == null ? 0 : [...picks.values()].reduce((n, p) => n + p.size, 0);

/** The shape that each topic picked whole sends, by topic. */
type WholePicks = Map<string, json.Shape | null>;

/** @returns picks with topic picked whole to send shape, or dropped when not picked. */
const withWhole = (
  picks: WholePicks,
  topic: string,
  picked: boolean,
  shape: json.Shape | null,
): WholePicks => {
  const next = new Map(picks);
  if (picked) next.set(topic, shape);
  else next.delete(topic);
  return next;
};

/** @returns picks with the picks of topic replaced by value. */
const withTopic = (
  picks: Map<string, TopicPick>,
  topic: string,
  shapes: json.Shape[],
  value: Picks,
): Map<string, TopicPick> => {
  const next = new Map(picks);
  if (value.size === 0) next.delete(topic);
  else next.set(topic, { topic, shapes, picks: value });
  return next;
};

/**
 * @returns picks with the picks of topic moved onto the shapes of a new sample of it. A
 * pick of a shape that the new sample lacks drops.
 */
const rebase = (
  picks: Map<string, TopicPick>,
  topic: string,
  shapes: json.Shape[],
): Map<string, TopicPick> => {
  const pick = picks.get(topic);
  if (pick == null) return picks;
  const keys = new Set(shapes.map(json.shapeKey));
  const kept: Picks = new Map([...pick.picks].filter(([key]) => keys.has(key)));
  return withTopic(picks, topic, shapes, kept);
};

/**
 * @returns the value that a pane shows for a field of a shape, as a field of the given
 * kind.
 */
const valueOf = (
  key: string,
  field: json.InferredField,
  kind: payload.Kind,
  newest: unknown[],
): ICD.Picker.Value => ({
  key,
  name: field.pointer === "" ? "Whole value" : field.pointer,
  sample: show(newestValue(newest, field.pointer)),
  dataType: ICD.VALUE_TYPES[kind],
});

/**
 * @returns the title of the fields of a shape: its keys, its record count, and the
 * pointer of the field that tells its records apart, if any.
 */
const titleOf = (shape: json.Shape, label: Params["label"]): string => {
  const keys = shape.sources.map(label).join(", ");
  const records = pluralize("record", shape.count, true);
  const present = shape.present == null ? undefined : shape.fields[shape.present];
  return `${keys} · ${records}${present == null ? "" : ` with ${present.pointer}`}`;
};

const PaneWarning = ({ warning }: { warning: string | null }) =>
  warning == null ? null : (
    <Text.Text
      level="small"
      status="warning"
      className={CSS.BE("kafka-discover", "warning")}
    >
      {warning}
    </Text.Text>
  );

interface MessageSelectProps {
  /** The title of the fields whose message the select picks. */
  title: string;
  options: Option[];
  /** The key of the message shown, or undefined for a new message. */
  value?: icd.MessageKey;
  /** Called with the key of the picked message, or null for a new message. */
  onChange: (choice: icd.MessageKey | null) => void;
}

/** Picks one of options, or a new message, for the fields of a shape. */
const MessageSelect = ({ title, options, value, onChange }: MessageSelectProps) => {
  const choose = (next: string) => onChange(next === NEW_MESSAGE ? null : next);
  return (
    <Select.Simple<string>
      resourceName="message"
      searchHidden
      allowNone={false}
      value={value ?? NEW_MESSAGE}
      onChange={choose}
      // The select can show a message other than the choice, so picking the shown one
      // still makes it the choice.
      onReselect={choose}
      variant="floating"
      triggerProps={{ variant: "shadow", "aria-label": `Message of ${title}` }}
    >
      {options.map(({ name, fit: { message } }) => (
        <Select.Item<string> key={message.key} itemKey={message.key}>
          {`${message.name} of ${name}`}
        </Select.Item>
      ))}
      <Select.Item<string> itemKey={NEW_MESSAGE}>New message</Select.Item>
    </Select.Simple>
  );
};

interface TopicValuesProps {
  name: string;
  /** What the browse says of the topic, when a browse answered. */
  note?: string;
  /** Says what the browse or the sample could not read, or null for nothing. */
  warning: string | null;
  sample: kafka.SampledTopic;
  reads: Reads;
  /** The ICD messages that the new records of the topic read. */
  found: Found;
  choices: Choices;
  onChoiceChange: (shape: string, choice: icd.MessageKey | null) => void;
  /** Whether a stored message of the topic has no ICD yet, as the search reads on. */
  searching: boolean;
  /**
   * The keys of the picked shapes whose new records read a held message in the planned
   * add. Absent, each picked shape reads the message that found fits to it.
   */
  reused?: Set<string>;
  label: Params["label"];
  value: Picks;
  onChange: (value: Picks) => void;
  /** The text of each Default input. */
  defaults: FieldDefaults;
  /** The Default inputs of the fields that the planned add creates. */
  inputs?: Inputs;
  onDefaultChange: (shape: string, pointer: string, text: string) => void;
  focus?: Omit<Focus, "topic">;
}

/** The fields of each shape of a sample of a topic, to pick. */
const TopicValues = ({
  name,
  note,
  warning,
  sample,
  reads,
  found,
  choices,
  onChoiceChange,
  searching,
  reused,
  label,
  value,
  onChange,
  defaults: texts,
  inputs,
  onDefaultChange,
  focus,
}: TopicValuesProps) => {
  const { shapes } = sample;
  const free = freeShapes(shapes, reads);
  // Shapes can share a pointer, so each field takes the index of its shape too.
  const fields = new Map<string, [shape: string, pointer: string]>();
  const resolved = resolve(found, free, groupsOf(free, reads), choices);
  const groups = shapes.map((shape, i): ICD.Picker.ValueGroup => {
    const newest = newestFirst(sample, shape);
    const extendable = isExtendable(shape, reads);
    const block = blockOf(shape, reads);
    const taken = takenPointers(shape, reads);
    const carried = carriedFields(shape, reads);
    const shapeKey = json.shapeKey(shape);
    const position = free.indexOf(shape);
    // A search that reads on can still change the reading.
    const waits = searching && position >= 0;
    const res =
      block == null && !waits && position >= 0 ? resolved[position] : undefined;
    // The records of a shape with no new record read a message for its kind. The user
    // chooses it only when they all read one ICD.
    const kinds = block == null ? found.kinds.get(shapeKey) : undefined;
    const kind = kinds?.length === 1 ? kinds[0] : undefined;
    const choice = choices.get(shapeKey);
    const chosen = kind == null ? res?.option?.fit : kindTarget(kind, choice).fit;
    // A message that the add appends a field to for another shape can stop fitting.
    const unfit =
      chosen != null && value.has(shapeKey) && reused != null && !reused.has(shapeKey);
    const fit = unfit ? undefined : chosen;
    let note: string | undefined;
    if (block != null) note = block.note;
    else if (waits) note = SEARCHING;
    else if (unfit) note = `${chosen.message.name} no longer fits`;
    else if (res?.movedWith != null)
      note = `Moved with ${titleOf(free[res.movedWith], label)}`;
    else if (res != null && chosen == null && choice !== null)
      note = tieNote(found, shape, position, res.icd);
    else if (kind != null && chosen == null && choice !== null)
      note = fitsNote(kind.tied);
    const title = titleOf(shape, label);
    let options: Option[] = [];
    if (kind != null) options = kind.options;
    else if (res != null) options = found.options[position];
    return {
      title,
      note,
      control:
        options.length === 0 ? undefined : (
          <MessageSelect
            title={title}
            options={options}
            value={fit?.message.key}
            onChange={(choice) => onChoiceChange(shapeKey, choice)}
          />
        ),
      values: shape.fields.map((f, j): ICD.Picker.Value => {
        const key = `${i}${f.pointer}`;
        fields.set(key, [json.shapeKey(shape), f.pointer]);
        let lock: ICD.Picker.Lock | undefined;
        if (block != null) lock = block.lock;
        else if (j === shape.index) lock = ICD.Picker.INDEX;
        else if (taken.has(f.pointer))
          lock = carried.has(f.pointer) ? ANY_KEY : ICD.Picker.TAKEN;
        else if (!extendable) lock = NOT_EXTENDABLE;
        const notes = [
          ...(fit != null && fit.missing.includes(f.pointer)
            ? [`Adds to ${fit.message.name}`]
            : []),
          ...(f.optional ? ["Missing from some records"] : []),
        ];
        const shown = { ...valueOf(key, f, ICD.readKind(f), newest), lock };
        if (notes.length > 0) shown.note = notes.join(" · ");
        const input = inputs?.get(shapeKey);
        if (input?.has(f.pointer) === true) {
          shown.default = texts.get(shapeKey)?.get(f.pointer) ?? "";
          const problem = input.get(f.pointer);
          if (problem != null) shown.problem = problem;
        }
        return shown;
      }),
    };
  });
  const picked = shapes.flatMap((shape, i) =>
    [...(value.get(json.shapeKey(shape)) ?? [])].map((p) => `${i}${p}`),
  );
  const handleChange = (keys: string[]) => {
    const next: Picks = new Map();
    for (const key of keys) {
      const field = fields.get(key);
      if (field == null) throw new Error(`No field has the key ${key}`);
      const [shape, pointer] = field;
      next.set(shape, new Set([...(next.get(shape) ?? []), pointer]));
    }
    onChange(next);
  };
  const defaults = defaultsOf(shapes, reads);
  const focused = shapes.findIndex((shape) => json.shapeKey(shape) === focus?.shape);
  return (
    <>
      <ICD.Picker.PaneHeader
        title={name}
        note={note}
        free={countOf(defaults)}
        picked={picked.length}
        onPickAll={() => onChange(defaults)}
        onClear={() => onChange(new Map())}
      />
      <PaneWarning warning={warning} />
      <ICD.Picker.Values
        noun="Field"
        groups={groups}
        value={picked}
        onChange={handleChange}
        onDefaultChange={(key, text) => {
          const field = fields.get(key);
          if (field == null) throw new Error(`No field has the key ${key}`);
          onDefaultChange(field[0], field[1], text);
        }}
        focus={
          focus == null || focused < 0
            ? undefined
            : { key: `${focused}${focus.pointer}`, request: focus.request }
        }
      />
    </>
  );
};

interface WholeValuesProps {
  name: string;
  note?: string;
  warning: string | null;
  sample: kafka.SampledTopic;
  /** The shape that a pick of the topic sends. */
  shape: json.Shape;
  label: Params["label"];
  /** The held messages that a pick of the topic can send. */
  fits: Fits;
  /** The message that the user chose, null for a new message, or absent for none. */
  choice?: icd.MessageKey | null;
  onChoiceChange: (choice: icd.MessageKey | null) => void;
  formats: ICD.Formats;
}

/** The fields that a pick of a whole topic sends. */
const WholeValues = ({
  name,
  note,
  warning,
  sample,
  shape,
  label,
  fits,
  choice,
  onChoiceChange,
  formats,
}: WholeValuesProps) => {
  const client = Synnax.use();
  const newest = newestFirst(sample, shape);
  const option = chosenOf(fits, choice);
  const chosen = option?.fit;
  const title = titleOf(shape, label);
  const held = ICD.jsonFields(chosen?.message);
  const values = shape.fields.map((f): ICD.Picker.Value => {
    const value = valueOf(f.pointer, f, f.kind, newest);
    if (chosen?.missing.includes(f.pointer) === true)
      return { ...value, note: `Adds to ${chosen.message.name}` };
    const field = held.find(({ pointer }) => pointer === f.pointer);
    const timed =
      field != null &&
      option != null &&
      ICD.Write.sendsWriteTime(field, { client, formats, icd: option.icd });
    return timed ? { ...value, note: "Sends the write time" } : value;
  });
  const group: ICD.Picker.ValueGroup = {
    title,
    note: chosen == null && choice !== null ? fitsNote(fits.tied) : undefined,
    control:
      fits.options.length === 0 ? undefined : (
        <MessageSelect
          title={title}
          options={fits.options}
          value={chosen?.message.key}
          onChange={onChoiceChange}
        />
      ),
    values,
  };
  return (
    <>
      <ICD.Picker.PaneHeader title={name} note={note} />
      <PaneWarning warning={warning} />
      <ICD.Picker.Values noun="Field" groups={[group]} />
    </>
  );
};

const pickedOf = (
  picked: number,
  free: number | null,
): ICD.Picker.TreeItem["picked"] => {
  if (picked === 0) return "none";
  return free != null && picked >= free ? "all" : "some";
};

const SKELETON: ICD.Picker.SkeletonItem[] = [
  [0, "14ch"],
  [0, "10ch"],
  [0, "16ch"],
  [0, "12ch"],
];

type ContentProps = Modals.ContentProps<Params, Result> & { kind: Kind };

const Content = ({
  device,
  topic: initial,
  topics: held,
  reads: readsOf = readNothing,
  label,
  formats = NO_FORMATS,
  home,
  addDisabledReason,
  plan,
  close,
  kind,
}: ContentProps) => {
  const { whole = false } = kind;
  const icds = ICD.useValues(formats);
  const client = Synnax.use();
  const editable = (key: icd.Key) => ICD.editable({ client, formats, icd: key });
  const [term, setTerm] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const [entered, setEntered] = useState<string[]>([]);
  const [picks, setPicks] = useState<Map<string, TopicPick>>(() => new Map());
  const [choices, setChoices] = useState<Map<string, Choices>>(() => new Map());
  const [defaults, setDefaults] = useState<Map<string, FieldDefaults>>(() => new Map());
  const [focus, setFocus] = useState<Focus | null>(null);
  const [queued, setQueued] = useState<{ record: string | null } | null>(null);
  // A topic that the user selects takes no focus from a refused add.
  const select = (topic: string) => {
    setSelected(topic);
    setFocus(null);
  };
  const [wholePicks, setWholePicks] = useState<WholePicks>(() => new Map());
  // The message that the user chose for each topic picked whole, by topic.
  const [wholeChoices, setWholeChoices] = useState<Choices>(() => new Map());
  const [format, setFormat] = useState<Format | null>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const { result, listen, follow, reads } = ICD.Picker.useListen<Listing, Sample>(
    async (client) => {
      const answer = await browseTopics(client, device);
      return { ...answer, key: id.create(), listedAt: TimeStamp.now() };
    },
    { message: "Failed to list topics", name: device.name },
    [device.key],
  );
  const listing = result.data;

  const loadSample = async (topic: string): Promise<kafka.SampledTopic | null> => {
    reads.set(topic, { variant: "loading" });
    try {
      const data = await follow((client) => sampleTopic(client, device, topic));
      if (data == null) return null;
      reads.set(topic, { variant: "success", data });
      setPicks((prev) => rebase(prev, topic, data.shapes));
      setWholePicks((prev) =>
        prev.has(topic)
          ? withWhole(
              prev,
              topic,
              true,
              array.maxBy(data.shapes, (shape) => shape.count) ?? null,
            )
          : prev,
      );
      return data;
    } catch (e) {
      reads.set(topic, {
        variant: "error",
        status: status.fromException(e, {
          message: "Failed to read records",
          name: topic,
        }),
      });
      return null;
    }
  };

  const listed = listing?.topics ?? NO_TOPICS;
  const listedNames = new Set(listed.map(({ name }) => name));
  const unlisted = unique
    .unique([...held, ...entered, ...picks.keys(), ...wholePicks.keys()])
    .filter((name) => name !== "" && !listedNames.has(name));
  const entries: Entry[] = [
    ...listed.map((t): Entry => ({ name: t.name, listed: t })),
    ...unlisted.map((name): Entry => ({ name, listed: null })),
  ].sort(compare.by(({ name }) => name));
  // A failed browse shows its error until the user selects a topic.
  let firstActive: string | null = null;
  if (listing != null)
    firstActive = entries.some(({ name }) => name === initial)
      ? initial
      : ((entries.find((e) => e.listed != null && sampleable(e)) ?? entries.at(0))
          ?.name ?? null);
  const active = selected ?? firstActive;
  const activeEntry = entries.find(({ name }) => name === active) ?? null;
  const activeSample = active == null ? undefined : reads.get(active);
  useEffect(() => {
    if (activeEntry != null && sampleable(activeEntry) && activeSample == null)
      void loadSample(activeEntry.name);
  }, [activeEntry, activeSample, loadSample]);

  const storedIn = (topic: string): icd.MessageKey[] => {
    const sample = reads.get(topic);
    if (sample?.variant !== "success") return [];
    return storedAt(topic, freeShapes(sample.data.shapes, readsOf(topic)), device);
  };
  const opened = new Set(
    icds.flatMap(({ messages }) => messages.map(({ key }) => key)),
  );
  // A pick of a whole topic never reads a message of an ICD.
  const searched = whole
    ? []
    : unique.unique([...(active == null ? [] : [active]), ...picks.keys()]);
  const holders = ICD.Stored.useHolders(
    searched.flatMap(storedIn).filter((m) => !opened.has(m)),
  );
  const holds = (message: icd.MessageKey): boolean =>
    holders.icds.some(({ messages }) => messages.some(({ key }) => key === message));
  /**
   * @returns the ICDs whose messages new records of topic can read: each open ICD, and
   * each ICD that holds a message stored at the topic.
   */
  const candidatesOf = (
    topic: string,
  ): Pick<icd.ICD, "key" | "name" | "messages">[] => {
    const stored = new Set(storedIn(topic));
    return [
      ...icds,
      ...holders.icds.filter(({ messages }) =>
        messages.some(({ key }) => stored.has(key)),
      ),
    ];
  };
  const searchingIn = (topic: string): boolean =>
    holders.searching && storedIn(topic).some((m) => !opened.has(m) && !holds(m));

  // The picks that the add makes. A shape that its pane locks picks nothing.
  const added = [...picks.values()]
    .flatMap((pick): TopicPick[] => {
      const held = readsOf(pick.topic);
      const extendable = new Set(
        pick.shapes.filter((s) => isExtendable(s, held)).map(json.shapeKey),
      );
      const kept: Picks = new Map(
        [...pick.picks].filter(([key]) => extendable.has(key)),
      );
      if (kept.size === 0) return [];
      const texts = defaults.get(pick.topic);
      const next = {
        ...pick,
        picks: kept,
        ...(texts == null ? {} : { defaults: texts }),
      };
      const sample = reads.get(pick.topic);
      if (sample?.variant !== "success") return [next];
      const found = findReading(
        pick.topic,
        sample.data,
        held,
        device,
        candidatesOf(pick.topic),
        home,
      );
      const free = freeShapes(sample.data.shapes, held);
      const ofTopic = choices.get(pick.topic) ?? NO_CHOICES;
      const resolved = resolve(found, free, groupsOf(free, held), ofTopic);
      const targets = targetsOf(found, free, resolved, kept);
      const kinds = new Map(
        [...found.kinds].map(([shape, fits]) => [
          shape,
          fits.map((f) => kindTarget(f, ofTopic.get(shape))),
        ]),
      );
      return [
        {
          ...next,
          ...(targets == null ? {} : { targets }),
          ...(kinds.size === 0 ? {} : { kinds }),
        },
      ];
    })
    .sort(compare.by(({ topic }) => topic));
  const addedOf = (topic: string): Picks | undefined =>
    added.find((pick) => pick.topic === topic)?.picks;
  const planned = plan?.(added, holders.icds);
  const reusedIn = (topic: string): Set<string> | undefined =>
    planned == null ? undefined : (planned.reused.get(topic) ?? NO_SHAPES);

  const trimmed = term.trim();
  const visible = entries.filter(({ name }) => search.matches(name, trimmed));
  // The pane shows the active topic only while the list shows it.
  const shown =
    activeEntry != null && visible.includes(activeEntry) ? activeEntry : null;
  const items = visible.map((entry): ICD.Picker.TreeItem => {
    const { name, listed: topic } = entry;
    const sample = reads.get(name);
    let picked = countOf(addedOf(name));
    let free =
      sample?.variant === "success"
        ? countOf(defaultsOf(sample.data.shapes, readsOf(name)))
        : null;
    if (whole) {
      picked = wholePicks.has(name) ? 1 : 0;
      free = 1;
    }
    let meta =
      topic != null ? formatRate(topic.rate) : listing == null ? "" : "Not listed";
    if (picked > 0) meta = `${picked} selected`;
    else if (!whole && topic != null && !topic.readable) meta = "No access";
    else if (topic != null && !holdsRecords(topic)) meta = "Empty";
    else if (held.includes(name)) meta = "In task";
    const loading = sample?.variant === "loading";
    return {
      key: name,
      name,
      meta,
      picked: pickedOf(picked, free),
      disabled: loading || (!whole && (!sampleable(entry) || free === 0)),
      loading,
    };
  });

  const pickWhole = async (topic: string) => {
    if (wholePicks.has(topic)) {
      setWholePicks((prev) => withWhole(prev, topic, false, null));
      return;
    }
    const sample = reads.get(topic);
    const entry = entries.find(({ name }) => name === topic);
    let data = sample?.variant === "success" ? sample.data : null;
    // A failed read still picks the topic, so the user can add a target offline.
    if (data == null && (entry == null || sampleable(entry)))
      data = await loadSample(topic);
    const shape = array.maxBy(data?.shapes ?? [], (shape) => shape.count) ?? null;
    setWholePicks((prev) => withWhole(prev, topic, true, shape));
  };

  const handlePick = async (topic: string) => {
    select(topic);
    if (whole) {
      await pickWhole(topic);
      return;
    }
    const sample = reads.get(topic);
    const data = sample?.variant === "success" ? sample.data : await loadSample(topic);
    if (data == null) return;
    const defaults = defaultsOf(data.shapes, readsOf(topic));
    setPicks((prev) => {
      const picked = countOf(prev.get(topic)?.picks);
      const all = countOf(defaults) > 0 && picked >= countOf(defaults);
      return withTopic(prev, topic, data.shapes, all ? new Map() : defaults);
    });
  };

  const handleTerm = () => {
    setEntered((prev) => unique.unique([...prev, trimmed]));
    select(trimmed);
    setTerm("");
    if (whole) void pickWhole(trimmed);
  };

  const browsing = result.variant === "loading";
  const browseFailed = result.variant === "error";
  const reading = entries.find(({ name }) => reads.get(name)?.variant === "loading");
  // The write dialog counts the topics it can write that the cluster does not list.
  let statusText = pluralize("topic", whole ? entries.length : listed.length, true);
  if (browsing) statusText = "Listing topics";
  else if (reading != null) statusText = `Reading ${reading.name}`;
  else if (browseFailed) statusText = "Failed to list topics";
  else if (listing?.truncated === true) statusText += ", list is full";

  let emptyMessage = "The cluster has no topics.";
  if (trimmed !== "") emptyMessage = `No topic matches “${trimmed}”.`;
  else if (listing == null) emptyMessage = "Search for a topic to read it by name.";
  const unknownTerm = trimmed !== "" && !entries.some(({ name }) => name === trimmed);
  const addTerm = `${kind.verb} “${trimmed}”`;
  // The tree shows its empty content once a browse answers.
  const answered = listing != null || browseFailed;
  const termInEmpty = unknownTerm && answered && visible.length === 0;
  let tree: ReactNode;
  if (answered)
    tree = (
      <ICD.Picker.Tree
        key={listing?.key ?? "unlisted"}
        nodes={visible.map(({ name }) => ({ key: name }))}
        items={items}
        active={active}
        onActivate={select}
        onPick={(topic) => void handlePick(topic)}
        emptyContent={
          <ICD.Picker.Notice
            message={emptyMessage}
            action={termInEmpty ? addTerm : undefined}
            onClick={handleTerm}
          />
        }
      />
    );
  else tree = <ICD.Picker.TreeSkeleton items={SKELETON} />;

  const activeTopic = shown?.listed ?? null;
  const fill = whole ? NO_FIELDS : ADD_EMPTY;
  let pane: ReactNode;
  if (shown == null && browseFailed)
    pane = <Status.Summary center status={result.status} />;
  else if (shown == null && listing == null)
    pane = <ICD.Picker.PaneSkeleton noun="Field" />;
  else if (shown == null)
    pane = <ICD.Picker.Notice message="Select a topic to see its records." />;
  else if (whole && format != null)
    pane = (
      <ICD.Picker.Notice
        message={`Each picked topic sends “${format.message.name}”.`}
      />
    );
  else if (activeTopic != null && !activeTopic.readable)
    pane = <ICD.Picker.Notice message={whole ? `${UNREADABLE} ${fill}` : UNREADABLE} />;
  else if (activeTopic != null && !holdsRecords(activeTopic))
    pane = <ICD.Picker.Notice message={`${NO_RECORDS} ${fill}`} />;
  else if (activeSample == null || activeSample.variant === "loading")
    pane = <ICD.Picker.PaneSkeleton noun="Field" title={shown.name} />;
  else if (activeSample.variant === "error" && whole) {
    const topic = shown.name;
    pane = (
      <Flex.Box center>
        <Flex.Box y align="start" gap="medium">
          <Status.Summary center={false} status={activeSample.status} />
          <Button.Button variant="outlined" onClick={() => void loadSample(topic)}>
            <Icon.Refresh />
            Retry
          </Button.Button>
        </Flex.Box>
      </Flex.Box>
    );
  } else if (activeSample.variant === "error")
    pane = <Status.Summary center status={activeSample.status} />;
  else if (activeSample.data.shapes.length > 0) {
    const topic = shown.name;
    const { data } = activeSample;
    const warning = [
      activeTopic == null || activeTopic.error === ""
        ? null
        : `Could not measure every partition. ${activeTopic.error}`,
      data.error === "" ? null : `Could not read every record. ${data.error}`,
    ]
      .filter((w) => w != null)
      .join(" ");
    const note =
      listing == null
        ? undefined
        : activeTopic == null
          ? "Not listed by the cluster"
          : describeTopic(activeTopic, listing.listedAt);
    const shape = array.maxBy(data.shapes, (shape) => shape.count);
    pane =
      whole && shape != null ? (
        <WholeValues
          key={`${listing?.key}/${topic}`}
          name={topic}
          note={note}
          warning={warning === "" ? null : warning}
          sample={data}
          shape={shape}
          label={label}
          fits={findWhole(data, shape, icds, editable, home)}
          formats={formats}
          choice={wholeChoices.get(topic)}
          onChoiceChange={(choice) =>
            setWholeChoices((prev) => new Map(prev).set(topic, choice))
          }
        />
      ) : (
        <TopicValues
          key={`${listing?.key}/${topic}`}
          name={topic}
          note={note}
          warning={warning === "" ? null : warning}
          sample={data}
          reads={readsOf(topic)}
          found={findReading(
            topic,
            data,
            readsOf(topic),
            device,
            candidatesOf(topic),
            home,
          )}
          choices={choices.get(topic) ?? NO_CHOICES}
          onChoiceChange={(shape, choice) =>
            setChoices((prev) => {
              // The latest choice comes last, so it wins its group.
              const ofTopic = new Map(prev.get(topic));
              ofTopic.delete(shape);
              return new Map(prev).set(topic, ofTopic.set(shape, choice));
            })
          }
          searching={searchingIn(topic)}
          reused={reusedIn(topic)}
          label={label}
          value={addedOf(topic) ?? new Map()}
          onChange={(value) =>
            setPicks((prev) => withTopic(prev, topic, data.shapes, value))
          }
          defaults={defaults.get(topic) ?? NO_DEFAULTS}
          inputs={planned?.inputs.get(topic)}
          onDefaultChange={(shape, pointer, text) =>
            setDefaults((prev) => withDefault(prev, topic, shape, pointer, text))
          }
          focus={focus?.topic === topic ? focus : undefined}
        />
      );
  } else if (whole && activeSample.data.missing)
    pane = (
      <Status.Summary
        center
        variant="info"
        message="Topic does not exist yet"
        description={`${NO_FIELDS} Add fields in the target pane.`}
      />
    );
  else if (activeSample.data.error !== "")
    pane = (
      <Status.Summary
        center
        variant="warning"
        message="Read no records"
        description={activeSample.data.error}
      />
    );
  else pane = <ICD.Picker.Notice message={`${NO_JSON_RECORDS} ${fill}`} />;

  const count = whole
    ? wholePicks.size
    : added.reduce((n, p) => n + countOf(p.picks), 0);
  // An add refuses while a Default input spells no default, and focuses that input.
  const waitsFor = (record: string | null): boolean =>
    added.some(({ topic }) => searchingIn(topic)) ||
    (record != null && searchingIn(record));
  const wholeOf = (): WholePick[] =>
    [...wholePicks]
      .map(([topic, shape]): WholePick => {
        const sample = reads.get(topic);
        if (shape == null || sample?.variant !== "success") return { topic, shape };
        const fits = findWhole(sample.data, shape, icds, editable, home);
        const option = chosenOf(fits, wholeChoices.get(topic));
        if (option == null) return { topic, shape };
        return { topic, shape, fit: { icd: option.icd, ...option.fit } };
      })
      .sort(compare.by(({ topic }) => topic));
  const readDisabledReason = (p?: Plan): string | undefined =>
    p == null
      ? undefined
      : ICD.addDisabledReason({
          client,
          formats,
          edits: editsOf(p, home),
          holders: holders.icds,
        });
  let disabledReason: string | undefined;
  if (!whole) disabledReason = readDisabledReason(planned);
  else if (
    addDisabledReason != null &&
    format == null &&
    wholeOf().some(({ fit }) => fit == null)
  )
    disabledReason = addDisabledReason;
  const finish = (record: string | null) => {
    if (waitsFor(record)) {
      setQueued({ record });
      return;
    }
    // A finished search can find an ICD that the user cannot edit.
    const reason =
      record == null
        ? disabledReason
        : readDisabledReason(plan?.(added, holders.icds, record));
    if (reason != null) return;
    const problem = planned == null ? undefined : findProblem(planned);
    if (problem != null) {
      const { topic, shape, pointer } = problem;
      setSelected(topic);
      if (!visible.some(({ name }) => name === topic)) setTerm("");
      setFocus((prev) => ({
        topic,
        shape,
        pointer,
        request: (prev?.request ?? 0) + 1,
      }));
      return;
    }
    close({
      topics: added,
      record,
      whole: wholeOf(),
      format,
      holders: holders.icds,
    });
  };

  // An add that a search holds runs with the plan of the finished search.
  const waiting = queued != null && waitsFor(queued.record);
  useEffect(() => {
    if (queued == null || waiting) return;
    setQueued(null);
    finish(queued.record);
  }, [queued, waiting]);

  let emptyRecord: ReactNode = null;
  if (
    !unknownTerm &&
    !whole &&
    shown != null &&
    (activeTopic == null || activeTopic.readable)
  )
    emptyRecord = (
      <ICD.Picker.SideAction
        disabledReason={readDisabledReason(plan?.(added, holders.icds, shown.name))}
        onClick={() => finish(shown.name)}
      >
        Add an empty record
      </ICD.Picker.SideAction>
    );

  return (
    <ICD.Picker.Root value={FRAME} className={CSS.B("kafka-discover")}>
      <Modal.Header icon={<Icon.Logo.Kafka />}>{kind.title}</Modal.Header>
      <ICD.Picker.Bar />
      <ICD.Picker.Frame itemKey={FRAME} hint={kind.hint}>
        <ICD.Picker.Status
          status={statusText}
          loading={browsing || reading != null}
          onListen={listen}
        />
        <ICD.Picker.Side>
          <ICD.Picker.Search
            ref={searchRef}
            value={term}
            onChange={setTerm}
            placeholder="Search topics"
          />
          <ICD.Picker.SideList>{tree}</ICD.Picker.SideList>
          {!termInEmpty && (
            <ICD.Picker.SideAction
              onClick={unknownTerm ? handleTerm : () => searchRef.current?.focus()}
            >
              {unknownTerm ? addTerm : `${kind.verb} a topic by name`}
            </ICD.Picker.SideAction>
          )}
          {emptyRecord}
          {whole && (
            <Flex.Box y empty className={CSS.BE("kafka-discover", "format")}>
              <ICD.MessageFormatField
                icdKey={format?.icd}
                message={format?.message.key}
                onChange={(icdKey, message) => setFormat({ icd: icdKey, message })}
                onClear={() => setFormat(null)}
                formats={payload.FORMATS}
                helpText={FORMAT_HELP}
                padHelpText
              />
            </Flex.Box>
          )}
        </ICD.Picker.Side>
        <ICD.Picker.Pane>{pane}</ICD.Picker.Pane>
      </ICD.Picker.Frame>
      <ICD.Picker.Footer
        counts={[[kind.noun, count]]}
        idle={kind.noun}
        loading={queued != null}
        disabledReason={disabledReason}
        onAdd={() => finish(null)}
        onCancel={() => close()}
      >
        {count > 0 && (
          <Text.Text level="small" color={10}>
            {`${pluralize(kind.noun, count, true)} selected`}
          </Text.Text>
        )}
      </ICD.Picker.Footer>
    </ICD.Picker.Root>
  );
};

/**
 * Creates a hook that opens a dialog of the topics of a cluster and of the task. The
 * user picks fields of the records of a topic, or whole topics, as kind says. The
 * dialog resolves with the picks, or null when the user closes it.
 */
export const createDiscoverModal = (kind: Kind): Modals.PromptHook<Params, Result> => {
  const Dialog = (props: Modals.ContentProps<Params, Result>) => (
    <Content {...props} kind={kind} />
  );
  return Modals.createPrompt<Result, Params>(Dialog);
};
