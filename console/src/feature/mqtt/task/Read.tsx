// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/task/Form.css";

import {
  type batch,
  type channel,
  DisconnectedError,
  type enumeration,
  icd,
  mqtt,
  type scale,
  type Synnax,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useExclusiveCallback } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { DataType, deep, map, payload, primitive, uuid } from "@synnaxlabs/x";
import {
  createContext,
  type Dispatch,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  type SetStateAction,
  useContext,
  useRef,
  useState,
} from "react";

import { Broker } from "@/feature/mqtt/broker";
import type { Kind } from "@/feature/mqtt/task/discover/Discover";
import { createDiscoverModal } from "@/feature/mqtt/task/discover/modal";
import type { Target } from "@/feature/mqtt/task/discover/reuse";
import {
  groupOf,
  type ShapePick,
  type TopicPick,
} from "@/feature/mqtt/task/discover/Topics";
import { createSparkplugEntry, namePrefix } from "@/feature/mqtt/task/entries";
import { EntryItem, EntryLabel } from "@/feature/mqtt/task/EntryLabel";
import type { Leaf } from "@/feature/mqtt/task/leaves";
import { QoSField } from "@/feature/mqtt/task/QoSField";
import {
  sparkplugChannelName,
  sparkplugPropertiesKey,
} from "@/feature/mqtt/task/sparkplug";
import { SparkplugTagFields } from "@/feature/mqtt/task/SparkplugTagFields";
import {
  retrieveStored,
  saveStored,
  type StoredBroker,
} from "@/feature/mqtt/task/stored";
import {
  deployReadConfigZ,
  type HeldEntry,
  type HeldMessage,
  type PlainReadEntry,
  READ_SCHEMAS,
  type ReadEntry,
  type ReadSchemas,
  type SparkplugReadEntry,
} from "@/feature/mqtt/task/types";
import { wrapForm } from "@/feature/mqtt/task/wrapForm";
import { CSS } from "@/platform/css";
import type { Device as PlatformDevice } from "@/platform/device";
import { Empty } from "@/platform/empty";
import { ICD } from "@/platform/icd";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<ReadSchemas>>();

const plainPath = (key: string) =>
  deep.variant(root.config.entries[key], "type", "plain");

/** The open form of one ICD. */
interface Format {
  key: icd.Key;
  form: ICD.FormatForm;
}

/** @returns the messages of the ICDs of keys, reading the open one from its form. */
const readMessages = async (
  client: Synnax,
  format: Format | undefined,
  keys: icd.Key[],
): Promise<ICD.Messages> => {
  const messages = await ICD.retrieveMessages(
    client,
    keys.filter((key) => key !== format?.key),
  );
  if (format != null) messages.set(format.key, format.form.value().messages);
  return messages;
};

const isPlain = (entry: ReadEntry): entry is PlainReadEntry => entry.type === "plain";

/** A topic, and the fields that a pick adds to its message format. */
interface Draft {
  type: "plain";
  topic: string;
  fields: icd.JSONField[];
  /** The new enumerations that fields link. */
  enumerations: ICD.UnnamedEnumeration[];
  /** The key of the field in fields that times a new message. */
  time?: icd.FieldKey;
  /**
   * The pointer of the field that each document of a new message holds. Absent when the
   * message reads every document of the topic.
   */
  present?: string;
  /**
   * The position, in the reads of the entry of a held topic, of the message that the
   * draft extends. Absent for a new message.
   */
  read?: number;
  /** The ICD of a new topic, and the held message that the draft reads, if any. */
  target?: Target;
  /** The Default input of each field that takes a default. */
  inputs: ICD.Reuse.Inputs;
}

/** What the discovery dialog adds: topics to read and Sparkplug B tags. */
type Addition = Draft | SparkplugReadEntry;

const isDraft = (addition: Addition): addition is Draft => addition.type === "plain";

/** Which fields of a draft take a Default input, and the texts of the inputs. */
interface DraftInputs {
  /** The text of each Default input of the topic. */
  texts: ICD.Reuse.FieldDefaults;
  /**
   * @returns the key of the shape whose Default input gives the field at pointer its
   * default, or undefined when the field takes none.
   */
  shapeOf: (pointer: string) => string | undefined;
}

/** @param time - The pointer of the leaf that times the message. */
const createDraft = (
  topic: string,
  leaves: Leaf[] = [],
  time?: string,
  present?: string,
  defaults?: DraftInputs,
): Draft => {
  const names = ICD.fieldNames(leaves.map(({ pointer }) => pointer));
  const read = leaves.map((l, i) => ICD.createReadField(l, names[i]));
  const inputs: ICD.Reuse.Inputs = new Map();
  const fields = read.map((r, i) => {
    const { pointer } = leaves[i];
    const shape = defaults?.shapeOf(pointer);
    return shape == null || defaults == null
      ? r.field
      : ICD.Reuse.withInput(r, shape, pointer, defaults.texts, inputs);
  });
  return {
    type: "plain",
    topic,
    fields,
    enumerations: read.flatMap(({ enumeration }) => enumeration ?? []),
    time: fields.find(({ pointer }) => pointer === time)?.key,
    present,
    inputs,
  };
};

/** @returns the leaves of a pick, with its timestamp. */
const pickedLeaves = ({ shape, pointers, index }: ShapePick): Leaf[] =>
  shape.leaves.filter((l) => pointers.has(l.pointer) || l.pointer === index);

/** What the drafts of the topics of one add share. */
interface DraftContext {
  /** The text of each Default input of the topic. */
  texts: ICD.Reuse.FieldDefaults;
  /** The target of each shape of a new topic, by shape key. */
  targets?: Map<string, Target>;
  /** The messages that the entry of a held topic reads. */
  held?: HeldMessage[];
  /**
   * The pointers that the drafts before append to each held message, by message key.
   * Gains the pointers of the drafts of the topic.
   */
  gained: Map<icd.MessageKey, Set<string>>;
}

/**
 * @returns the drafts of the picks of a topic. The picks of the shapes whose documents
 * the Core gives one held message make one draft that extends it. Each other picked
 * shape reads the message of its target, else a new message. A field takes a Default
 * input when some documents that its message reads lack it: an optional field of a new
 * message or an extension, or a field that a reused message gains. The timestamp of a
 * shape takes none, and neither does a field that an earlier draft adds to the same
 * message.
 */
const draftsOf = (
  topic: string,
  pick: TopicPick,
  { texts, targets, held, gained }: DraftContext,
): Draft[] => {
  const { added, extended } = groupOf(pick);
  const optional = ({ shape }: ShapePick, pointer: string): boolean =>
    pointer !== shape.index &&
    shape.leaves.some((l) => l.pointer === pointer && l.optional);
  /** @returns the pointers that message gains and that no draft before adds to it. */
  const gain = (message: icd.MessageKey | undefined, pointers: string[]): string[] => {
    if (message == null) return pointers;
    const had = map.getOrInsert(gained, message, () => new Set<string>());
    const gains = pointers.filter((pointer) => !had.has(pointer));
    gains.forEach((pointer) => had.add(pointer));
    return gains;
  };
  const drafts = added.map((p): Draft => {
    const target = targets?.get(p.shape.key);
    const fit = target?.fit;
    const leaves = pickedLeaves(p);
    const pointers = leaves.map(({ pointer }) => pointer);
    // The documents that a reused message read before lack each field that it gains.
    const takes = new Set(
      fit == null
        ? pointers.filter((pointer) => optional(p, pointer))
        : gain(
            fit.message.key,
            pointers.filter((pointer) => fit.missing.includes(pointer)),
          ).filter((pointer) => pointer !== p.shape.index),
    );
    const draft = createDraft(topic, leaves, p.index, p.shape.present, {
      texts,
      shapeOf: (pointer) => (takes.has(pointer) ? p.shape.key : undefined),
    });
    return target == null ? draft : { ...draft, target };
  });
  for (const [read, picks] of extended) {
    const leaves = ICD.mergeFields(picks.flatMap(pickedLeaves));
    const index = picks.find((p) => p.index != null)?.index;
    const gains = gain(
      held?.[read]?.key,
      leaves.map(({ pointer }) => pointer),
    );
    // The first pick whose documents can lack a field gives its input.
    const givers = new Map<string, string>();
    for (const pointer of gains) {
      const giver = picks.find((p) => p.pointers.has(pointer) && optional(p, pointer));
      if (giver != null) givers.set(pointer, giver.shape.key);
    }
    const defaults = { texts, shapeOf: (pointer: string) => givers.get(pointer) };
    drafts.push({ ...createDraft(topic, leaves, index, undefined, defaults), read });
  }
  return drafts;
};

const NO_TEXTS: ICD.Reuse.FieldDefaults = new Map();

const DISCOVER_KIND: Kind<Addition> = {
  title: "Add data",
  hint: "Select the values to read. Each one becomes a field of the message format.",
  tagHint: "Select the tags to read. Each one becomes a channel.",
  noun: "field",
  tagNoun: "tag",
  indexed: true,
  create: ({ topics, tags, targets, defaults }, entries) => {
    const gained = new Map<icd.MessageKey, Set<string>>();
    return [
      ...[...topics].flatMap(([topic, pick]) => {
        const entry = entries.find((e) => e.type === "plain" && e.topic === topic);
        return draftsOf(topic, pick, {
          texts: defaults.get(topic) ?? NO_TEXTS,
          targets: targets.get(topic),
          held: entry?.type === "plain" ? entry.messages : undefined,
          gained,
        });
      }),
      ...[...tags.values()].map((t) => createSparkplugEntry(t)),
    ];
  },
  inputsOf: (additions) => {
    const inputs = new Map<string, ICD.Reuse.Inputs>();
    for (const addition of additions) {
      if (!isDraft(addition)) continue;
      const ofTopic = map.getOrInsert(inputs, addition.topic, () => new Map());
      for (const [shape, pointers] of addition.inputs)
        ofTopic.set(shape, new Map([...(ofTopic.get(shape) ?? []), ...pointers]));
    }
    return inputs;
  },
  // A topic that the task reads keeps its first message.
  createTopic: (topic) => ({ ...createDraft(topic), read: 0 }),
  createTag: () => createSparkplugEntry(),
};

const useDiscoverModal = createDiscoverModal(DISCOVER_KIND);

/** @returns the channels that the bindings and tags of entries write. */
const writtenChannels = (entries: ReadEntry[]): Set<channel.Key> =>
  ICD.writtenChannels(
    entries.filter(isPlain),
    entries.filter((e): e is SparkplugReadEntry => !isPlain(e)).map((t) => t.channel),
  );

/** @returns where the broker stores the channels of the messages of entry. */
const storedSource = ({
  topic,
  messages,
}: Pick<PlainReadEntry, "topic" | "messages">): ICD.Stored.Source => ({
  key: topic,
  messages,
});

/** @returns a message for the fields of a draft, named after its topic and kind. */
const createMessage = (
  { topic, fields, present }: Draft,
  taken: icd.Message[],
): icd.Message => {
  const message = ICD.createMessage(ICD.kindName(topic, present), fields, taken);
  if (present == null) return message;
  const match: icd.JSONMatch = { type: "present", pointer: present };
  return { ...message, payload: { format: "json", fields, match } };
};

type Read = Pick<icd.ReadMessage, "message" | "time" | "bindings">;

/** A message of an ICD that a topic reads. */
interface TopicRead {
  topic: string;
  icd: icd.Key;
  read: Read;
}

/**
 * @returns an entry for each topic of reads, which reads its messages in order.
 * @throws if two reads of a topic are in different ICDs, as an entry reads one ICD.
 */
const entriesOf = (reads: TopicRead[]): PlainReadEntry[] => {
  const byTopic = new Map<string, { icd: icd.Key; messages: Read[] }>();
  for (const { topic, icd: key, read } of reads) {
    const entry = map.getOrInsert(byTopic, topic, () => ({ icd: key, messages: [] }));
    if (entry.icd !== key) throw new Error(`The reads of ${topic} are in two ICDs`);
    entry.messages.push(read);
  }
  return [...byTopic].map(([topic, { icd: key, messages }]) =>
    mqtt.plainReadEntryZ.parse({ type: "plain", icd: key, topic, messages }),
  );
};

interface AddTopicsResult {
  /** The entries of the topics that the task does not read yet. */
  added: PlainReadEntry[];
  /**
   * The bindings that each held entry gains, by entry key. A read with no position is a
   * new message that the entry reads after its others. An entry whose message is gone
   * reads the new one. An entry whose message had no fields gains the time field.
   */
  held: {
    key: string;
    read?: number;
    message?: icd.MessageKey;
    time?: icd.FieldKey;
    bindings: icd.ReadBinding[];
  }[];
}

/** @returns the bindings of the fields of a draft that the message reads. */
type Bind = (
  draft: Draft,
  fields: icd.JSONField[],
  message: icd.MessageKey,
) => icd.ReadBinding[];

/** @returns the new enumerations of drafts, by key. */
const enumerationsOf = (
  drafts: Draft[],
): Map<enumeration.Key, ICD.UnnamedEnumeration> =>
  new Map(drafts.flatMap(({ enumerations }) => enumerations).map((e) => [e.key, e]));

/** A new ICD with a message for each of a set of drafts. */
interface NewICD {
  icd: icd.New;
  /** The new enumerations that the fields of the messages link. */
  enumerations: enumeration.New[];
  /** The entries that read the messages. */
  added: PlainReadEntry[];
}

/** @returns an ICD named name with a message for each of drafts. */
const planICD = (name: string, drafts: Draft[], bind: Bind): NewICD => {
  const messages: icd.Message[] = [];
  for (const draft of drafts) messages.push(createMessage(draft, messages));
  const key = uuid.create();
  const fields = messages.flatMap((m) => ICD.jsonFields(m));
  const added = entriesOf(
    drafts.map((d, i) => ({
      topic: d.topic,
      icd: key,
      read: {
        message: messages[i].key,
        time: d.time,
        bindings: bind(d, ICD.fieldsToBind(d.fields, d.time), messages[i].key),
      },
    })),
  );
  return {
    icd: { key, name, messages },
    enumerations: ICD.nameEnumerations(name, fields, enumerationsOf(drafts)),
    added,
  };
};

/**
 * Where a draft goes: a held message it extends or reads, or an ICD for its new
 * message.
 */
interface Destination {
  /** The entry that reads the topic of the draft, if any. */
  entry?: PlainReadEntry;
  icd: icd.Key;
  /** The held message that the draft appends fields to. Absent for a new message. */
  extended?: icd.Message;
  /** The held message that the draft starts to read. */
  reused?: icd.Message;
}

/**
 * @returns where draft goes, or undefined when its new message goes to a new ICD.
 * @param home - The ICD that takes the new messages of new topics, if any.
 * @throws if the ICD of draft has no message of the fit of its target.
 */
const destinationOf = (
  draft: Draft,
  entries: PlainReadEntry[],
  messages: ICD.Messages,
  home?: icd.Key,
): Destination | undefined => {
  const entry = entries.find((e) => e.topic === draft.topic);
  if (entry != null && draft.read != null)
    return {
      entry,
      icd: entry.icd,
      extended: ICD.messageOf(messages, entry, draft.read),
    };
  const key = entry?.icd ?? draft.target?.icd ?? home;
  if (key == null) return undefined;
  const fit = draft.target?.fit;
  if (fit == null) return { entry, icd: key };
  const reused = messages.get(key)?.find((m) => m.key === fit.message.key);
  if (reused == null) throw new Error(`No held message has the key ${fit.message.key}`);
  return { entry, icd: key, reused };
};

/** @returns where draft goes. @throws if it goes to a new ICD. */
const placeOf = (
  draft: Draft,
  entries: PlainReadEntry[],
  messages: ICD.Messages,
  home?: icd.Key,
): Destination => {
  const destination = destinationOf(draft, entries, messages, home);
  if (destination == null)
    throw new Error(`No ICD takes the message of ${draft.topic}`);
  return destination;
};

/**
 * @returns the field of fields that holds the values of f, a field of draft. Only a
 * timestamp field at its pointer holds the time field.
 */
const holderOf = (
  fields: icd.JSONField[],
  f: icd.JSONField,
  { time }: Draft,
): icd.JSONField | undefined =>
  fields.find((h) =>
    f.key === time
      ? h.pointer === f.pointer && h.type === "timestamp"
      : ICD.Reuse.covers(h, f.pointer),
  );

/** @returns the fields of draft that no field of message holds. */
const lackingOf = (draft: Draft, message: icd.Message): icd.JSONField[] =>
  draft.fields.filter((f) => holderOf(ICD.jsonFields(message), f, draft) == null);

/**
 * @returns the edits that addTopics makes to ICDs for drafts. A draft whose message
 * goes to a new ICD edits none.
 */
const editsOf = (
  drafts: Draft[],
  entries: PlainReadEntry[],
  messages: ICD.Messages,
  home?: icd.Key,
): ICD.Edit[] =>
  drafts.flatMap((draft): ICD.Edit[] => {
    const destination = destinationOf(draft, entries, messages, home);
    if (destination == null) return [];
    const { icd: key, extended, reused } = destination;
    if (reused != null)
      return lackingOf(draft, reused).length === 0
        ? []
        : [{ icd: key, appendsTo: reused.key }];
    if (extended == null) return [{ icd: key }];
    // A topic added by name that the task reads adds no fields.
    return draft.fields.length === 0 ? [] : [{ icd: key, appendsTo: extended.key }];
  });

interface AddTopicsParams {
  client: Synnax;
  /**
   * The form of the ICD that takes the new messages of new topics. Absent, a new ICD
   * takes those of the drafts with no target.
   */
  format?: Format;
  /** The name of the new ICD. */
  name: string;
  entries: PlainReadEntry[];
  drafts: Draft[];
  bind: Bind;
}

interface PlaceParams {
  drafts: Draft[];
  entries: PlainReadEntry[];
  /** The messages of each ICD. Gains each new message. */
  messages: ICD.Messages;
  /** The ICD that takes the new messages of new topics, if any. */
  home?: icd.Key;
  bind: Bind;
  inserterOf: (key: icd.Key) => ICD.Inserter;
}

/** What placeDrafts adds to ICDs, as the task reads it. */
interface Placement {
  /** The fields that the drafts put in each ICD. */
  fields: Map<icd.Key, icd.JSONField[]>;
  held: AddTopicsResult["held"];
  /** The messages that topics no entry reads read. */
  reads: TopicRead[];
}

/**
 * Appends each draft's fields to the held message of its topic, or inserts a new
 * message for it, through the inserter of its ICD. Binds only the fields that it
 * inserts, so a field whose pointer the message held before the add gets no binding. A
 * time field whose pointer the message holds names and binds the held field. A draft
 * that starts to read a held message appends the fields it lacks, and binds the field
 * that holds each field of the draft. Drafts that add a value at one pointer to one
 * message add one field, which each of them binds.
 */
const placeDrafts = ({
  drafts,
  entries,
  messages,
  home,
  bind,
  inserterOf,
}: PlaceParams): Placement => {
  const placement: Placement = { fields: new Map(), held: [], reads: [] };
  const added = new Map<icd.MessageKey, icd.JSONField[]>();
  const grow = (key: icd.Key, message: icd.Message, fields: icd.JSONField[]) => {
    const grown = ICD.withFields(message, fields);
    messages.set(
      key,
      (messages.get(key) ?? []).map((m) => (m.key === grown.key ? grown : m)),
    );
    map.getOrInsert(added, grown.key, () => []).push(...fields);
    return grown;
  };
  for (const draft of drafts) {
    const {
      entry,
      icd: key,
      extended,
      reused,
    } = placeOf(draft, entries, messages, home);
    const { read } = draft;
    const placed = map.getOrInsert(placement.fields, key, () => []);
    if (entry != null && extended != null) {
      const earlier = added.get(extended.key) ?? [];
      const planned = draft.fields.map(
        (f) => earlier.find(({ pointer }) => pointer === f.pointer) ?? f,
      );
      const time =
        planned[draft.fields.findIndex(({ key }) => key === draft.time)]?.key;
      const appended = ICD.appendFields(inserterOf(key), extended, planned);
      placed.push(...appended);
      const fields = ICD.jsonFields(grow(key, extended, appended));
      const boundKey = (key: icd.FieldKey) => ICD.boundKey(fields, planned, time, key);
      const bound = new Set(planned.map(({ key }) => boundKey(key)));
      const heldTime = time == null ? undefined : boundKey(time);
      placement.held.push({
        key: entry.key,
        read,
        time: heldTime,
        bindings: bind(
          draft,
          ICD.fieldsToBind(
            fields.filter(({ key }) => bound.has(key)),
            heldTime,
          ),
          extended.key,
        ),
      });
      continue;
    }
    const { time } = draft;
    if (reused != null) {
      const appended = ICD.appendFields(
        inserterOf(key),
        reused,
        lackingOf(draft, reused),
      );
      placed.push(...appended);
      const grown = grow(key, reused, appended);
      const fields = ICD.jsonFields(grown);
      const holders = new Set(
        draft.fields.flatMap((f) => holderOf(fields, f, draft)?.key ?? []),
      );
      const stamp = draft.fields.find(({ key }) => key === time);
      const heldTime = stamp == null ? undefined : holderOf(fields, stamp, draft)?.key;
      const started: Read = {
        message: grown.key,
        time: heldTime,
        bindings: bind(
          draft,
          ICD.fieldsToBind(
            fields.filter(({ key }) => holders.has(key)),
            heldTime,
          ),
          grown.key,
        ),
      };
      if (entry == null)
        placement.reads.push({ topic: draft.topic, icd: key, read: started });
      else placement.held.push({ key: entry.key, ...started });
      continue;
    }
    const prior = messages.get(key) ?? [];
    const created = createMessage(draft, prior);
    inserterOf(key).insert(PICD.formPath.messages, created, prior.at(-1)?.key);
    placed.push(...ICD.jsonFields(created));
    messages.set(key, [...prior, created]);
    const bindings = bind(draft, ICD.fieldsToBind(draft.fields, time), created.key);
    if (entry == null)
      placement.reads.push({
        topic: draft.topic,
        icd: key,
        read: { message: created.key, time: draft.time, bindings },
      });
    else
      placement.held.push({
        key: entry.key,
        read,
        message: created.key,
        time: draft.time,
        bindings,
      });
  }
  return placement;
};

/**
 * Appends each draft's fields to the message format of its topic, in the ICD of its
 * entry. A new topic reads the held message of its target, which gains the fields it
 * lacks. A topic with no format gets a new message, named after the topic, in the ICD
 * of its entry or target, or in the ICD of the form, else in a new ICD. One batch
 * creates the enumerations that the new fields link and the new ICD, and edits the
 * other ICDs. Then the edits to the ICD of the form go through the form, planned from
 * its value after the batch.
 */
const addTopics = async ({
  client,
  format,
  name,
  entries,
  drafts,
  bind,
}: AddTopicsParams): Promise<AddTopicsResult> => {
  const home = format?.key;
  const messages = await readMessages(client, format, [
    ...entries.map((e) => e.icd),
    ...drafts.flatMap(({ target }) => target?.icd ?? []),
  ]);
  const byICD = new Map<icd.Key, Draft[]>();
  const homeless: Draft[] = [];
  for (const draft of drafts) {
    const destination = destinationOf(draft, entries, messages, home);
    if (destination == null) homeless.push(draft);
    else map.getOrInsert(byICD, destination.icd, () => []).push(draft);
  }
  const created = homeless.length === 0 ? undefined : planICD(name, homeless, bind);
  const own = home == null ? [] : (byICD.get(home) ?? []);
  if (home != null) byICD.delete(home);
  const actions = new Map<icd.Key, icd.Action[]>();
  const placement = placeDrafts({
    drafts: [...byICD.values()].flat(),
    entries,
    messages,
    home,
    bind,
    inserterOf: (key) => ICD.actionInserter(map.getOrInsert(actions, key, () => [])),
  });
  // A plan on the form as it is now names the enumerations of its new fields. It binds
  // nothing, as bind reserves stored channels.
  const planned = placeDrafts({
    drafts: own,
    entries,
    messages: new Map(messages),
    home,
    bind: () => [],
    inserterOf: () => ICD.actionInserter([]),
  });
  const unnamed = enumerationsOf(drafts);
  const named = (key: icd.Key, name: string, { fields }: Placement) =>
    ICD.nameEnumerations(name, fields.get(key) ?? [], unnamed);
  // readMessages read these ICDs, so the client cache serves them.
  const others = await client.icds.retrieve([...byICD.keys()]);
  const enumerations = [
    ...(created?.enumerations ?? []),
    ...(format == null ? [] : named(format.key, format.form.value().name, planned)),
    ...others.flatMap(({ key, name }) => named(key, name, placement)),
  ];
  const requests: batch.Request[] = [
    ...(enumerations.length === 0
      ? []
      : [client.enumerations.createRequest(enumerations, { renameIfTaken: true })]),
    ...(created == null
      ? []
      : [client.icds.createRequest(created.icd, { renameIfTaken: true })]),
    ...[...actions].map(([key, pending]) => client.icds.dispatchRequest(key, pending)),
  ];
  if (requests.length > 0) await client.batch.send(requests);
  // The form can change during the batch, so its edits read it again in one tick.
  format?.form.batch(() => {
    const { held, reads } = placeDrafts({
      drafts: own,
      entries,
      messages: new Map([[format.key, format.form.value().messages]]),
      home,
      bind,
      inserterOf: () => format.form,
    });
    placement.held.push(...held);
    placement.reads.push(...reads);
  });
  return {
    added: [...(created?.added ?? []), ...entriesOf(placement.reads)],
    held: placement.held,
  };
};

const SourceItem = (props: Tree.ItemRenderProps<string>) => (
  <EntryItem
    {...props}
    path={root.config.entries[props.itemKey]}
    channel={
      deep.variant(root.config.entries[props.itemKey], "type", "sparkplug").channel
    }
  />
);

/** @returns the props that the panels of a message of a topic share. */
const useMessageProps = (
  device: StoredBroker,
  path: deep.Path<PlainReadEntry>,
  read: number,
): Omit<ICD.MessageSectionsProps, "format"> => {
  const topic = PForm.useFieldValue(path.topic);
  const prefix = namePrefix(device.name, topic);
  return {
    path,
    read,
    prefix,
    sourceLabel: "Arrival time",
  };
};

interface MessagePanelProps {
  path: deep.Path<PlainReadEntry>;
  /** The index of the message in the topic's reads. */
  read: number;
  format: ICD.FormatForm;
  device: StoredBroker;
}

const MessageSections = ({ device, path, read, format }: MessagePanelProps) => {
  const props = useMessageProps(device, path, read);
  return <ICD.MessageSections {...props} format={format} />;
};

interface MessageDetailsProps extends MessagePanelProps {
  onAddField: () => void;
  bindDisabled: boolean;
}

const MessageDetails = ({
  device,
  path,
  read,
  format,
  onAddField,
  bindDisabled,
}: MessageDetailsProps) => {
  const props = useMessageProps(device, path, read);
  return (
    <ICD.MessageDetails
      {...props}
      format={format}
      matchTitle="Documents"
      anyLabel="Any document"
      onAddField={onAddField}
      addFieldDisabled={bindDisabled}
    />
  );
};

interface LastPayloadProps extends Pick<
  ICD.LastPayloadProps,
  "state" | "payload" | "field"
> {
  topic: string;
}

const LastPayload = ({ topic, ...rest }: LastPayloadProps) => (
  <ICD.LastPayload
    {...rest}
    pendingMessage={Broker.LISTENING}
    emptyMessage={`No message on ${topic} in ${Broker.BROWSE_DURATION.seconds} seconds.`}
  />
);

interface FieldDetailsProps
  extends MessagePanelProps, Pick<ICD.FieldDetailsProps, "field" | "scales"> {
  /** The listen of the topic, when it listens. */
  lastPayload?: ICD.LastPayloadState;
}

const FieldDetails = ({ device, lastPayload, ...rest }: FieldDetailsProps) => {
  const topic = PForm.useFieldValue(rest.path.topic);
  const message = PForm.useFieldValue(rest.path.messages[rest.read].message);
  const read = PForm.useFieldValue(PICD.formPath.messages[message].payload, {
    optional: true,
    ctx: rest.format,
  });
  const prefix = namePrefix(device.name, topic);
  return (
    <ICD.FieldDetails {...rest} prefix={prefix}>
      {lastPayload != null && read != null && read.format !== "json" && (
        <LastPayload
          state={lastPayload}
          payload={read}
          field={rest.field.key}
          topic={topic}
        />
      )}
    </ICD.FieldDetails>
  );
};

interface TopicDetailsProps {
  path: deep.Path<PlainReadEntry>;
  format: ICD.FormatForm;
  device: StoredBroker;
  /** Adds a field to the message of a topic that reads one. */
  onAddField: () => void;
  /** Adds a message to the topic, for documents that its messages do not cover. */
  onAddMessage: () => void;
  /** Makes a topic that reads one message read a message of any ICD. */
  onFormatChange: (icdKey: icd.Key, message: icd.Message) => void;
  /** Makes the topic read a new message of the format with no fields. */
  onFormatCreate: (format: payload.Format) => void;
  bindDisabled: boolean;
  /** The listen of the topic, when it listens. */
  lastPayload?: ICD.LastPayloadState;
}

/**
 * The subscription of a topic. A topic that reads one message also shows its
 * timestamp, which each message of a topic that reads several shows on its own.
 */
const TopicDetails: FC<TopicDetailsProps> = ({
  path,
  format,
  device,
  onAddField,
  onAddMessage,
  onFormatChange,
  onFormatCreate,
  bindDisabled,
  lastPayload,
}) => {
  const isPreview = Task.useIsPreview();
  const topic = PForm.useFieldValue(path.topic);
  const reads = PForm.useFieldValue(path.messages);
  const icdKey = PForm.useFieldValue(path.icd);
  const read = PForm.useFieldValue(
    PICD.formPath.messages[reads.length === 1 ? reads[0].message : ""].payload,
    { optional: true, ctx: format },
  );
  const encoding = read?.format;
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Section
          title="Subscription"
          actions={
            !isPreview && (
              <>
                {encoding != null && (
                  <ICD.AddField onClick={onAddField} disabled={bindDisabled} />
                )}
                <Button.Button variant="text" size="small" onClick={onAddMessage}>
                  <Icon.Add />
                  Add message
                </Button.Button>
              </>
            )
          }
        >
          <PForm.TextField path={path.topic} label="Topic" padHelpText={false} />
          {reads.length === 1 && (
            <ICD.MessageFormatField
              icdKey={icdKey}
              message={reads[0].message}
              onChange={onFormatChange}
              formats={payload.FORMATS}
              onCreate={onFormatCreate}
              disabled={bindDisabled}
              preview={isPreview}
            />
          )}
          <QoSField path={path.qos} />
          <PForm.CheckboxField
            path={path.retainedIgnored}
            label="Ignore retained"
            padHelpText={false}
          />
        </PForm.Section>
        {lastPayload != null && read != null && read.format !== "json" && (
          <LastPayload state={lastPayload} payload={read} topic={topic} />
        )}
        {reads.length === 1 && (
          <MessageSections path={path} read={0} format={format} device={device} />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

// A Sparkplug B DateTime tag reads into a timestamp channel.
const SPARKPLUG_HIDDEN_DATA_TYPES = [
  DataType.UUID,
  DataType.JSON,
  DataType.BYTES,
  DataType.VIDEO,
];

/** @returns the field of a tag, which reads whole into one channel at pointer "". */
const tagField = (
  deviceName: string,
  entry: SparkplugReadEntry,
): Task.ReadChannelField => ({
  key: entry.key,
  pointer: "",
  channel: entry.channel,
  name: primitive.isNonZero(entry.name)
    ? entry.name
    : sparkplugChannelName(deviceName, entry),
  dataType: entry.dataType,
});

/** @returns the scale of each tag and of each field of entries that has one. */
const scalesOf = (entries: ReadEntry[]): scale.Key[] => [
  ...ICD.scalesOf(entries.filter(isPlain)),
  ...Scale.keysOf(entries.filter((e) => e.type === "sparkplug")),
];

interface TagDetailsProps {
  path: deep.Path<SparkplugReadEntry>;
  device: StoredBroker;
}

const TagDetails: FC<TagDetailsProps> = ({ path, device }) => {
  const entry = PForm.useFieldValue(path);
  const entries = PForm.useFieldValue(root.config.entries);
  const plan = useContext(TagPlansContext).get(entry.key);
  const planned = plan == null ? undefined : Task.newChannelName(plan, entry.key);
  const defaultName = planned ?? sparkplugChannelName(device.name, entry);
  const name = primitive.isNonZero(entry.name) ? entry.name : defaultName;
  const { set } = PForm.useContext();
  // A new channel keeps the fraction of its scaled values. The user can pick another
  // data type after.
  const handleScaled = () => {
    if (entry.channel === 0) set(path.dataType, "float64");
  };
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Section title="Tag">
          <SparkplugTagFields path={path} />
        </PForm.Section>
        <PForm.Section title="Channel">
          <Task.ChannelNameField
            channel={entry.channel}
            namePath={path.name}
            defaultName={defaultName}
            plannedName={planned}
            skipped={entry.disabled}
          />
          <Task.Payload.DataTypeField
            path={path.dataType}
            channel={entry.channel}
            hideDataTypes={SPARKPLUG_HIDDEN_DATA_TYPES}
          />
        </PForm.Section>
        {Scale.shows(entry) && (
          <Scale.Section
            path={path.scale}
            rawPath={path.raw}
            channel={entry.channel}
            defaultName={name}
            scales={scalesOf(entries)}
            onScaled={handleScaled}
          />
        )}
      </PForm.Sections>
    </Flex.Box>
  );
};

/**
 * @returns a name for the next message of a topic, numbered after its count, that no
 * message of the ICD has.
 */
const nextMessageName = (entry: PlainReadEntry, taken: icd.Message[]): string => {
  const names = new Set(taken.map(({ name }) => name));
  const base = entry.topic === "" ? "Untitled" : entry.topic;
  let n = entry.messages.length + 1;
  while (names.has(`${base} ${n}`)) n++;
  return `${base} ${n}`;
};

interface EntriesProps {
  device: StoredBroker;
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The key of each message that the task made. */
  made: RefObject<Set<string>>;
}

/** The entries of the task as a tree, beside the details of the selected item. */
const Entries: FC<EntriesProps> = ({
  device,
  selected,
  onSelect,
  expanded,
  onExpand,
  made,
}) => {
  const client = PSynnax.use();
  const ctx = PForm.useContext();
  const handleError = Status.useErrorHandler();
  const discover = useDiscoverModal();
  const formats = ICD.useFormats();
  const { push } = PForm.useFieldList(root.config.entries);
  const entries = PForm.useFieldValue(root.config.entries);
  const stored = device.properties.read;
  const { dataTypes, bindDisabled } = ICD.Stored.useChannels(stored);
  const treeRef = useRef<HTMLDivElement>(null);
  const {
    tree,
    handleSelect,
    contextMenu,
    renderItem,
    current,
    addField,
    addMessage,
    setMessage,
    setNewMessage,
  } = ICD.Tree.use({
    sources: root.config.entries,
    sourceOf: (e) => (isPlain(e) ? e : null),
    pathOf: plainPath,
    SourceItem,
    // Starting reuses the channel that the device stores for the field's pointer,
    // unless another field reads it. A topic that reads one message also reuses the
    // channels of its earlier messages, so a new message format keeps its channels.
    bindDisabled,
    bindingOf: (key, read, field) => {
      const entry = ctx.get(plainPath(key)).value;
      const channels =
        entry.messages.length === 1
          ? ICD.Stored.channels(stored, storedSource(entry), entry.messages[0].message)
          : (ICD.Stored.of(stored, storedSource(entry), read)?.channels ?? {});
      const written = writtenChannels(ctx.get(root.config.entries).value);
      return ICD.Stored.bindingsOf(channels, [field], written, dataTypes)[0];
    },
    messageName: (entry, held) =>
      nextMessageName(ctx.get(plainPath(entry)).value, held),
    made,
    selected,
    onSelect,
    expanded,
    onExpand,
    treeRef,
  });
  const home = ICD.mostRead(entries.filter(isPlain));
  const format = home == null ? undefined : formats.get(home);
  const addDisabledReason = (
    additions: Addition[],
    holders: icd.ICD[],
  ): string | undefined =>
    ICD.addDisabledReason({
      client,
      formats,
      holders,
      edits: editsOf(
        additions.filter(isDraft),
        entries.filter(isPlain),
        new Map([
          ...ICD.messagesOf(formats),
          ...holders.map(({ key, messages }): [icd.Key, icd.Message[]] => [
            key,
            messages,
          ]),
        ]),
        home,
      ),
    });

  const add = async () => {
    if (client == null) throw new DisconnectedError();
    const plain = entries.filter(isPlain);
    const messages = ICD.messagesOf(formats);
    const held = entries.map((e): HeldEntry => {
      if (!isPlain(e)) return e;
      return {
        type: "plain",
        topic: e.topic,
        icd: e.icd,
        messages: e.messages.map(({ message: key }, r): HeldMessage => {
          const message = ICD.messageOf(messages, e, r);
          const match =
            message?.payload.format === "json" ? message.payload.match : undefined;
          return {
            key,
            name: message?.name ?? "",
            match,
            fields: ICD.jsonFields(message),
          };
        }),
      };
    });
    const additions = await discover({
      device,
      entries: held,
      addDisabledReason,
      formats,
      home,
    });
    if (additions == null || additions.length === 0) return;
    const drafts = additions.filter(isDraft);
    const tags = additions.filter((a): a is SparkplugReadEntry => !isDraft(a));
    const written = writtenChannels(entries);
    const bind: Bind = ({ topic }, fields, message) => {
      const entry = plain.find((e) => e.topic === topic) ?? { topic, messages: [] };
      return ICD.Stored.bindingsOf(
        ICD.Stored.channels(stored, storedSource(entry), message),
        fields,
        written,
        dataTypes,
      );
    };
    const { added, held: grown } =
      drafts.length === 0
        ? { added: [], held: [] }
        : await addTopics({
            client,
            format:
              home == null || format == null ? undefined : { key: home, form: format },
            name: device.name,
            entries: plain,
            drafts,
            bind,
          });
    push([...added, ...tags]);
    // A held message that the add starts to read stays in its ICD when the read goes.
    const reused = new Set(
      drafts.flatMap(({ target }) => target?.fit?.message.key ?? []),
    );
    for (const { messages } of added)
      for (const { message } of messages)
        if (!reused.has(message)) made.current.add(message);
    for (const { message } of grown)
      if (message != null && !reused.has(message)) made.current.add(message);
    grown.forEach(({ key, read: position, message, time, bindings }) => {
      const reads = plainPath(key).messages;
      if (position == null) {
        const added = icd.readMessageZ.parse({ message, time, bindings });
        return ctx.set(reads, [...ctx.get(reads).value, added]);
      }
      const read = reads[position];
      // The time field and bindings of a deleted message name fields it no longer has.
      if (message != null)
        ctx.set(read, icd.readMessageZ.parse({ message, time, bindings }));
      else {
        const { value } = ctx.get(read);
        ctx.set(read, {
          ...value,
          time: time ?? value.time,
          bindings: [...value.bindings, ...bindings],
        });
      }
    });
    const firstAddition = additions[0];
    const firstKey = isDraft(firstAddition)
      ? (
          entries.find((e) => isPlain(e) && e.topic === firstAddition.topic) ??
          added.find((e) => e.topic === firstAddition.topic)
        )?.key
      : firstAddition.key;
    if (firstKey == null) return;
    onSelect([firstKey]);
    tree.expand(firstKey);
    treeRef.current?.focus();
  };
  // Adds run one at a time, so a second click cannot make a second ICD.
  const addExclusive = useExclusiveCallback(add);
  const handleAdd = () => handleError(addExclusive, "Failed to add data");
  const isPreview = Task.useIsPreview();

  const entry =
    current == null ? undefined : entries.find(({ key }) => key === current.source);
  const entryFormat =
    entry != null && isPlain(entry) ? formats.get(entry.icd) : undefined;
  // The topic and field panes of a topic that reads one message share one listen.
  const single =
    entry != null && isPlain(entry) && entry.messages.length === 1 ? entry : undefined;
  const singleFormat = PForm.useFieldValue(
    PICD.formPath.messages[single?.messages[0].message ?? ""].payload.format,
    { optional: true, ctx: entryFormat },
  );
  const listened =
    single != null &&
    single.topic !== "" &&
    singleFormat != null &&
    singleFormat !== "json";
  const listenedTopic = listened ? single.topic : "";
  const lastPayloadState = ICD.useLastPayload({
    key: `${device.key}/${single?.key ?? ""}`,
    source: listenedTopic,
    sample: (client) => Broker.sampleTopic(client, device, listenedTopic),
  });
  const lastPayload = listened ? lastPayloadState : undefined;
  let details = null;
  let title = null;
  let detailsPath: deep.Target<unknown> | null = null;
  if (
    entry != null &&
    isPlain(entry) &&
    current?.kind === "field" &&
    entryFormat != null
  ) {
    const read = plainPath(entry.key).messages[current.read];
    const i = entry.messages[current.read].bindings.findIndex(
      ({ field }) => field === current.field.key,
    );
    detailsPath = i < 0 ? read : read.bindings[i];
    title = (
      <Text.Text level="p" weight={500} overflow="fade">
        {current.field.name}
      </Text.Text>
    );
    details = (
      <FieldDetails
        key={selected[0]}
        path={plainPath(entry.key)}
        read={current.read}
        field={current.field}
        format={entryFormat}
        device={device}
        lastPayload={lastPayload}
        scales={scalesOf(entries)}
      />
    );
  } else if (entry != null && current?.kind === "message" && entryFormat != null) {
    detailsPath = plainPath(entry.key).messages[current.read];
    title = <ICD.MessageLabel path={plainPath(entry.key)} read={current.read} />;
    details = (
      <MessageDetails
        key={selected[0]}
        path={plainPath(entry.key)}
        read={current.read}
        format={entryFormat}
        device={device}
        onAddField={() => addField(entry.key, current.read)}
        bindDisabled={bindDisabled}
      />
    );
  } else if (entry != null) {
    detailsPath = root.config.entries[entry.key];
    title = <EntryLabel path={root.config.entries[entry.key]} />;
    if (entry.type === "sparkplug")
      details = (
        <TagDetails
          key={entry.key}
          path={deep.variant(root.config.entries[entry.key], "type", "sparkplug")}
          device={device}
        />
      );
    else if (entryFormat != null)
      details = (
        <TopicDetails
          key={entry.key}
          path={plainPath(entry.key)}
          format={entryFormat}
          device={device}
          onAddField={() => addField(entry.key, 0)}
          onAddMessage={() => addMessage(entry.key)}
          onFormatChange={(icdKey, message) => setMessage(entry.key, icdKey, message)}
          onFormatCreate={(format) => setNewMessage(entry.key, format)}
          bindDisabled={bindDisabled}
          lastPayload={lastPayload}
        />
      );
  }
  return (
    <Task.Views.Panes
      listTitle="Entries"
      list={
        <Task.Views.TreeList
          {...tree}
          ref={treeRef}
          onSelect={handleSelect}
          menu={contextMenu}
          emptyMessage="No entries"
          addLabel="Add data"
          onAdd={handleAdd}
          addDisabled={bindDisabled}
        >
          {renderItem}
        </Task.Views.TreeList>
      }
      detailsPath={detailsPath}
      title={title ?? undefined}
    >
      {details ?? (
        <Empty.Action
          grow
          message="No entry selected"
          action={isPreview || bindDisabled ? undefined : "Add data"}
          onClick={handleAdd}
        />
      )}
    </Task.Views.Panes>
  );
};

/** The plan of each enabled tag, by entry key. */
const TagPlansContext = createContext<
  ReadonlyMap<string, Task.ReadChannelPlan | undefined>
>(new Map());
TagPlansContext.displayName = "MQTT.TagPlansContext";

/** The plan of a message or a tag, in the plan of the whole task. */
type SourcePlan =
  | { type: "message"; plan: ICD.MessagePlan }
  | { type: "tag"; plan: Task.ReadChannelPlan };

interface PlansProps extends PropsWithChildren {
  device: StoredBroker;
}

/**
 * Plans the channels of every message and tag that the task reads, together and as
 * deploying plans them, for the tree and the panes.
 */
const Plans = ({ device, children }: PlansProps): ReactElement => {
  const entries = PForm.useFieldValue(root.config.entries);
  const messages = ICD.useMessages();
  const enabled = entries.filter(({ disabled }) => !disabled);
  const bound = enabled.filter(isPlain).flatMap((source) =>
    source.messages.flatMap((read, r) => {
      const message = ICD.messageOf(messages, source, r);
      if (message == null) return [];
      const fields = ICD.readFields<ICD.Field>(message.payload.fields, read);
      return [{ source, read: r, message, fields }];
    }),
  );
  const tags = enabled.filter((e) => e.type === "sparkplug");
  const stored = device.properties.read;
  const sources = [
    ...bound.map((b) => ({
      key: b.source.key,
      position: b.read,
      topic: b.source.topic,
      read: b.source.messages[b.read],
      message: b.message,
      prefix: namePrefix(device.name, b.source.topic),
      props: ICD.Stored.of(stored, storedSource(b.source), b.read),
    })),
    ...tags.map((entry) => ({
      entry,
      name: device.name,
      props: device.properties.read[sparkplugPropertiesKey(entry)],
    })),
  ];
  const plans = Task.useChannelPlans<SourcePlan>(sources, (planner) => {
    const plan = planRead(planner, device, bound, tags, entries);
    return [
      ...plan.messages.map((p): SourcePlan => ({ type: "message", plan: p })),
      ...plan.tags.map((p): SourcePlan => ({ type: "tag", plan: p })),
    ];
  });
  const reads = bound.map(({ source, read }, i): ICD.PlannedRead => {
    const p = plans[i];
    return {
      path: plainPath(source.key),
      read,
      plan: p?.type === "message" ? p.plan : undefined,
    };
  });
  const tagPlans = new Map(
    tags.map((entry, i) => {
      const p = plans[bound.length + i];
      return [entry.key, p?.type === "tag" ? p.plan : undefined];
    }),
  );
  return (
    <ICD.Plans plans={reads}>
      <TagPlansContext value={tagPlans}>{children}</TagPlansContext>
    </ICD.Plans>
  );
};

const Content = ({ device }: PlatformDevice.TaskFormContentProps<StoredBroker>) => {
  const entries = PForm.useFieldValue(root.config.entries);
  const [selected, setSelected] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<string[]>(() =>
    ICD.Tree.initialExpanded(entries),
  );
  const made = useRef(new Set<string>());
  const plain = entries.filter(isPlain);
  const resolve = (entry: ReadEntry) => {
    if (entry.type !== "sparkplug") return {};
    const stored = device.properties.read[sparkplugPropertiesKey(entry)];
    return { channel: stored?.channels[""] ?? 0 };
  };
  const body = (
    <Plans device={device}>
      <Entries
        device={device}
        selected={selected}
        onSelect={setSelected}
        expanded={expanded}
        onExpand={setExpanded}
        made={made}
      />
    </Plans>
  );
  return (
    <>
      <ICD.WithFormats icdKeys={plain.map((e) => e.icd)}>{body}</ICD.WithFormats>
      <Task.BindChannels path={root.config.entries} resolve={resolve} />
    </>
  );
};

const Properties = () => <Broker.Select />;

const Form = wrapForm(Content);

/** The channels that deploying gives the messages and tags that a task reads. */
interface ReadPlan {
  /** The plan of each message, in the order that planRead takes them. */
  messages: ICD.MessagePlan[];
  /** The plan of each tag, in the order that planRead takes them. */
  tags: Task.ReadChannelPlan[];
}

/**
 * Plans the channels of each message and then each tag, in deploy order with one
 * planner. A message plans with the channels that entries bind and that earlier
 * messages keep, so it leaves a stored channel that another binding writes. Changes no
 * argument.
 */
const planRead = (
  planner: Task.Planner,
  dev: Pick<StoredBroker, "name" | "properties">,
  bound: ICD.BoundMessage<PlainReadEntry>[],
  tags: SparkplugReadEntry[],
  entries: ReadEntry[],
): ReadPlan => {
  const stored = dev.properties.read;
  const messages = ICD.planMessages(
    planner,
    bound,
    writtenChannels(entries),
    (b) => namePrefix(dev.name, b.source.topic),
    (b) => ICD.Stored.of(stored, storedSource(b.source), b.read),
  );
  const plans = tags.map((entry) => {
    const field = tagField(dev.name, entry);
    return Task.planReadChannels({
      planner,
      props: dev.properties.read[sparkplugPropertiesKey(entry)],
      fields: [field],
      namePrefix: field.name,
    });
  });
  return { messages, tags: plans };
};

/** Gives a tag its channel, as plan plans it. */
const applyTag = async (
  client: Synnax,
  dev: StoredBroker,
  entry: SparkplugReadEntry,
  plan: Task.ReadChannelPlan,
): Promise<void> => {
  const field = tagField(dev.name, entry);
  await Task.applyReadChannels(client, plan, [field], {
    read: dev.properties.read,
    key: sparkplugPropertiesKey(entry),
  });
  entry.channel = field.channel;
};

/**
 * Gives each field that a message reads its channel, as plan plans it, and stores the
 * channels under the message.
 */
const applyMessage = async (
  client: Synnax,
  dev: StoredBroker,
  bound: ICD.BoundMessage<PlainReadEntry>,
  plan: ICD.MessagePlan,
): Promise<void> => {
  const { source: entry, read: r } = bound;
  await ICD.applyMessage(client, bound, plan, {
    read: dev.properties.read,
    key: ICD.Stored.key(entry.topic, entry.messages[r].message),
  });
};

/** Gives each field and tag that an enabled entry reads a channel, and binds it. */
const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a broker for the task");
  const dev = await retrieveStored(client, config.device);
  const enabled = config.entries.filter(({ disabled }) => !disabled);
  const topics = enabled.filter(isPlain);
  const messages = await ICD.retrieveMessages(
    client,
    topics.map((e) => e.icd),
  );
  // Every format is checked before any channel is created.
  const bound = topics.flatMap((entry) =>
    entry.messages.map((_, read) =>
      ICD.boundMessage(messages, entry, read, entry.topic),
    ),
  );
  const before = deep.copy(dev.properties);
  try {
    const tags = enabled.filter((e) => e.type === "sparkplug");
    const plan = await Task.planChannels(client, (planner) =>
      planRead(planner, dev, bound, tags, config.entries),
    );
    for (const [i, message] of bound.entries())
      await applyMessage(client, dev, message, plan.messages[i]);
    for (const [i, entry] of tags.entries())
      await applyTag(client, dev, entry, plan.tags[i]);
  } finally {
    await saveStored(client, dev, before);
  }
  return [config, dev.rack];
};

const useRedeployTooltip = () => {
  const entries = PForm.useFieldValue(root.config.entries);
  return ICD.useRedeployTooltip(
    entries.filter(isPlain).map(({ icd }) => icd),
    { scales: scalesOf(entries) },
  );
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "mqtt_read",
  onConfigure,
  inputs: ({ entries }) => [
    ...ICD.readInputs(entries.filter(isPlain)),
    ...Task.readInputs(entries.filter((e) => e.type === "sparkplug")),
  ],
  useRedeployTooltip,
});
