// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, icd } from "@synnaxlabs/client";
import { type json, map, uuid } from "@synnaxlabs/x";

import {
  type Addition,
  type Appends,
  createAdditions,
  createExtensions,
  type Enumerations,
  type Extension,
  type FieldDefaults,
  type Inputs,
  type KindMessage,
  type MessagesOf,
  type Picks,
  readsOf,
  type Target,
  uniqueName,
} from "@/feature/kafka/task/additions";
import type { ReadRecord } from "@/feature/kafka/task/types";
import { ICD } from "@/platform/icd";

/** The fields picked from the shapes of a sample of one topic. */
export interface TopicPick {
  topic: string;
  shapes: json.Shape[];
  picks: Picks;
  /** The text of each Default input. Absent, none has text. */
  defaults?: FieldDefaults;
  /**
   * The target of each free shape, by position. Absent, every free shape gets a new
   * message in the ICD that the most records read.
   */
  targets?: (Target | undefined)[];
  /**
   * The targets of the kind of each shape, by shape key: one for each ICD whose records
   * read no message of the shape. Absent, each of those ICDs gets a new message.
   */
  kinds?: Map<string, Target[]>;
}

const NO_DEFAULTS: FieldDefaults = new Map();

const NO_KINDS = new Map<string, Target[]>();

/** What one add puts in the ICDs and the records of a task. */
export interface Plan {
  extensions: Extension[];
  kinds: KindMessage[];
  /** The additions of each topic, by topic name. */
  additions: Map<string, Addition[]>;
  /** The Default inputs of the fields that the add creates, by topic name. */
  inputs: Map<string, Inputs>;
  /** The keys of the shapes whose records read a held message, by topic name. */
  reused: Map<string, Set<string>>;
  /** The new enumerations that the fields of the add link, named for their ICDs. */
  enumerations: enumeration.New[];
}

/** A Default input whose text spells no default of its field. */
export interface Problem {
  topic: string;
  shape: string;
  pointer: string;
  /** Says why the text spells no default. */
  message: string;
}

/**
 * @returns each edit that plan makes to an ICD. A new message with no ICD goes to home,
 * else to a new ICD, which takes no edit.
 */
export const editsOf = (
  { additions, extensions, kinds }: Plan,
  home?: icd.Key,
): ICD.Edit[] => {
  const edits: ICD.Edit[] = [];
  for (const { icd: key = home, message, reused, appended = [] } of [
    ...additions.values(),
  ].flat()) {
    if (key == null) continue;
    if (reused !== true) edits.push({ icd: key });
    else if (appended.length > 0) edits.push({ icd: key, appendsTo: message.key });
  }
  for (const { icd: key, message, fields } of extensions)
    if (fields.length > 0) edits.push({ icd: key, appendsTo: message });
  for (const { icd: key } of kinds) edits.push({ icd: key });
  return edits;
};

/** @returns the first Default input of plan whose text spells no default, if any. */
export const findProblem = ({ inputs }: Plan): Problem | undefined => {
  for (const [topic, shapes] of inputs)
    for (const [shape, pointers] of shapes)
      for (const [pointer, message] of pointers)
        if (message != null) return { topic, shape, pointer, message };
  return undefined;
};

export interface PlanParams {
  topics: TopicPick[];
  /** The topic that gets a record of any key with no fields, or null for none. */
  record: string | null;
  recordsOf: (topic: string) => ReadRecord[];
  messagesOf: MessagesOf;
  /** The ICD that the most records read. Absent, new messages go in a new ICD. */
  home?: icd.Key;
  /** @returns the name of a new message for the records of topic with recordKey. */
  nameOf: (topic: string, recordKey: string) => string;
  /** @returns the name of the ICD of key, or of a new ICD for undefined. */
  icdName: (key?: icd.Key) => string;
}

const createMessage = (name: string): icd.Message => ({
  key: uuid.create(),
  name,
  payload: { format: "json", fields: [] },
});

/** @returns message with fields after its own fields. */
export const withFields = (
  message: icd.Message,
  fields: icd.JSONField[],
): icd.Message => {
  const { payload } = message;
  if (payload.format !== "json")
    throw new Error(`Message ${message.key} is not a JSON message`);
  return {
    ...message,
    payload: { ...payload, fields: [...payload.fields, ...fields] },
  };
};

/**
 * @returns what an add of the picks of topics puts in the ICDs and the records of a
 * task. Every topic first extends the messages that its records read. Then every topic
 * adds the records of its free keys, which see each extension. It changes no ICD and no
 * task.
 * @throws if a picked shape is not extendable.
 */
export const planAdd = ({
  topics,
  record,
  recordsOf,
  messagesOf,
  home,
  nameOf,
  icdName,
}: PlanParams): Plan => {
  // The messages of each ICD as the add leaves them so far.
  const drafts = new Map<icd.Key, icd.Message[]>();
  const draftOf: MessagesOf = (icdKey) => drafts.get(icdKey) ?? messagesOf(icdKey);
  // The new messages that additions put in each ICD, or in a new ICD for undefined.
  const making = new Map<icd.Key | undefined, icd.Message[]>();
  const takenIn = (icdKey?: icd.Key): icd.Message[] => [
    ...(icdKey == null ? [] : draftOf(icdKey)),
    ...(making.get(icdKey) ?? []),
  ];
  const plan: Plan = {
    extensions: [],
    kinds: [],
    additions: new Map(),
    inputs: new Map(),
    reused: new Map(),
    enumerations: [],
  };
  const created: Enumerations = new Map();
  const inputsOf = (topic: string): Inputs =>
    map.getOrInsert(plan.inputs, topic, () => new Map());
  const held = topics.map(({ topic }) => readsOf(recordsOf(topic), messagesOf));
  const nameIn = (topic: string) => (recordKey: string) => nameOf(topic, recordKey);
  for (const pick of topics) {
    const { topic, shapes, picks, defaults = NO_DEFAULTS, kinds: targets } = pick;
    const { extensions, kinds, reused } = createExtensions(
      shapes,
      picks,
      defaults,
      inputsOf(topic),
      created,
      recordsOf(topic),
      draftOf,
      nameIn(topic),
      targets ?? NO_KINDS,
    );
    plan.reused.set(topic, reused);
    for (const { icd: icdKey, message, fields } of extensions)
      drafts.set(
        icdKey,
        draftOf(icdKey).map((m) => (m.key === message ? withFields(m, fields) : m)),
      );
    for (const { icd: icdKey, message } of kinds)
      drafts.set(icdKey, [...draftOf(icdKey), message]);
    plan.extensions.push(...extensions);
    plan.kinds.push(...kinds);
  }
  const appends: Appends = new Map();
  for (const [i, pick] of topics.entries()) {
    const { topic, shapes, picks, defaults = NO_DEFAULTS, targets = [] } = pick;
    const added = createAdditions(
      shapes,
      picks,
      defaults,
      inputsOf(topic),
      created,
      held[i],
      (icdKey) => takenIn(icdKey ?? home),
      nameIn(topic),
      targets,
      appends,
    );
    if (added.length === 0) continue;
    plan.additions.set(topic, added);
    for (const { icd: icdKey, message, shape, reused } of added)
      if (reused !== true)
        map.getOrInsert(making, icdKey ?? home, () => []).push(message);
      else if (shape != null)
        map.getOrInsert(plan.reused, topic, () => new Set()).add(shape);
  }
  if (record != null) {
    const added = plan.additions.get(record) ?? [];
    // The empty record joins the ICD of the first addition of its topic.
    const icdKey = added.at(0)?.icd;
    const name = uniqueName(nameOf(record, ""), takenIn(icdKey ?? home));
    const empty: Addition = {
      ...(icdKey == null ? {} : { icd: icdKey }),
      message: createMessage(name),
      recordKeys: [""],
      fields: [],
    };
    plan.additions.set(record, [...added, empty]);
  }
  const named = (icdKey: icd.Key | undefined, fields: icd.JSONField[]) =>
    ICD.nameEnumerations(icdName(icdKey), fields, created);
  // A held message can hold the extensions of this add, so it names only its appends.
  plan.enumerations = [
    ...plan.extensions.flatMap(({ icd: k, fields }) => named(k, fields)),
    ...plan.kinds.flatMap(({ icd: k, message }) => named(k, ICD.jsonFields(message))),
    ...[...plan.additions.values()]
      .flat()
      .flatMap(({ icd: k, message, reused, appended = [] }) =>
        named(k ?? home, reused === true ? appended : ICD.jsonFields(message)),
      ),
  ];
  return plan;
};
