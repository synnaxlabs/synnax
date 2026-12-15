// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/task/discover/Discover.css";

import type { icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { type json, math, payload, search } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { useEffect, useState } from "react";

import {
  type Choices,
  findKinds,
  findReading,
  type Reading,
  type Target,
  targetsOf,
} from "@/feature/mqtt/task/discover/reuse";
import { TagPicker, type TagPicks } from "@/feature/mqtt/task/discover/Tags";
import {
  countOf,
  formatOf,
  type Held,
  type ListedTopic,
  type Reads,
  TopicPicker,
  type TopicPicks,
  useTopicListen,
} from "@/feature/mqtt/task/discover/Topics";
import type { StoredBroker } from "@/feature/mqtt/task/stored";
import type { HeldEntry } from "@/feature/mqtt/task/types";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";
import { Modals } from "@/platform/modals";

type Mode = "topics" | "sparkplug";

const FORMAT_HELP =
  "Optional. A topic with no format gets one from the kind of message it sends most.";

/** A message of an ICD. */
export interface Format {
  icd: icd.Key;
  message: icd.Message;
}

/** The values picked from topics and the tags picked from edge nodes. */
export interface Picks {
  topics: TopicPicks;
  tags: TagPicks;
  /** The message that each entry from a topic sends, when the dialog picked one. */
  format: Format | null;
  /** The held message that each whole topic sends. Absent, it sends a new one. */
  held: Map<string, ICD.Reuse.HeldFit>;
  /**
   * What the new documents of each shape of a topic read, by topic, then shape key.
   * Absent for a topic whose new messages go to the ICD of its entry, else to the ICD
   * that the most entries read.
   */
  targets: Map<string, Map<string, Target>>;
  /** The text of each Default input, by topic. */
  defaults: Map<string, ICD.Reuse.FieldDefaults>;
}

/** What a dialog adds to a task: the entries of a read or the targets of a write. */
export interface Kind<E> {
  /** Names the dialog. */
  title: string;
  /** Says what a picked value of a topic becomes, under the title of each pane. */
  hint: string;
  /** Says what a picked tag becomes. Defaults to hint. */
  tagHint?: string;
  /** Names what one picked value of a topic adds, such as "field". */
  noun: string;
  /** Names what one picked tag adds. Defaults to noun. */
  tagNoun?: string;
  /** Each pick is a whole topic, and a topic that the task holds takes none. */
  whole?: boolean;
  /** A pick of a topic that the task does not read takes its index too. */
  indexed?: boolean;
  /** Each entry from a topic sends a message that a field under the topics picks. */
  formatPickable?: boolean;
  /** @returns what the picks add to a task that holds the entries. */
  create: (picks: Picks, entries: HeldEntry[]) => E[];
  /**
   * @returns the Default input of each field that additions create and that takes a
   * default, by topic. Absent, no field takes one.
   */
  inputsOf?: (additions: E[]) => Map<string, ICD.Reuse.Inputs>;
  /** Says why the list can miss a topic. Set, adding a topic by name comes first. */
  unlistedHint?: string;
  /** @returns what a topic added by name adds. Absent, the dialog lists no topics. */
  createTopic?: (topic: string, picks: Picks) => E;
  /** @returns what a tag added by name adds. Absent, the dialog lists no tags. */
  createTag?: () => E;
}

export interface Params<E> {
  device: StoredBroker;
  /** What the task holds now. */
  entries: HeldEntry[];
  /**
   * @returns why an add of additions cannot go ahead, or undefined when it can. A topic
   * added by name that the user has not named yet is "".
   * @param holders - The ICDs that no form opens, whose messages new topics can read.
   */
  addDisabledReason?: (additions: E[], holders: icd.ICD[]) => string | undefined;
  /** The forms of the ICDs whose messages a topic picked whole can send. */
  formats?: ICD.Formats;
  /** The ICD that the most entries of the task use. */
  home?: icd.Key;
}

const NO_FORMATS: ICD.Formats = new Map();

const NO_CHOICES: Choices = new Map();

const NO_INPUTS: Map<string, ICD.Reuse.Inputs> = new Map();

export type DiscoverProps<E> = Modals.ContentProps<Params<E>, E[]> & {
  kind: Kind<E>;
};

export const Discover = <E,>({
  device,
  entries,
  addDisabledReason,
  formats = NO_FORMATS,
  home,
  close,
  kind,
}: DiscoverProps<E>) => {
  const { createTopic, createTag, noun, tagNoun = noun, hint, tagHint = hint } = kind;
  const [mode, setMode] = useState<Mode>(createTopic == null ? "sparkplug" : "topics");
  const [topicPicks, setTopicPicks] = useState<TopicPicks>(() => new Map());
  const [tagPicks, setTagPicks] = useState<TagPicks>(() => new Map());
  const [format, setFormat] = useState<Format | null>(null);
  const [choices, setChoices] = useState<Map<string, icd.MessageKey | null>>(
    () => new Map(),
  );
  const [defaults, setDefaults] = useState<Map<string, ICD.Reuse.FieldDefaults>>(
    () => new Map(),
  );
  const [focus, setFocus] = useState<ICD.Reuse.Focus | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [term, setTerm] = useState("");
  // A topic that the user selects takes no focus from a refused add.
  const select = (topic: string) => {
    setSelected(topic);
    setFocus(null);
  };
  const client = Synnax.use();
  const icds = ICD.useValues(formats);
  // A picked format sends for every topic, so no topic sends a held message.
  const reuses = kind.whole === true && format == null;
  const fitsOf = (shape: json.Shape) =>
    ICD.Reuse.findWhole(
      shape,
      icds,
      (key) => ICD.editable({ client, formats, icd: key }),
      home,
    );
  const held = new Map<string, ICD.Reuse.HeldFit>();
  if (reuses)
    for (const [topic, pick] of topicPicks) {
      const shape = formatOf(pick)?.shape.source;
      if (shape == null) continue;
      const option = ICD.Reuse.chosenOf(fitsOf(shape), choices.get(topic));
      if (option != null) held.set(topic, { icd: option.icd, ...option.fit });
    }
  const heldPicker: Held | undefined = reuses
    ? {
        fitsOf,
        timed: (key, field) =>
          ICD.Write.sendsWriteTime(field, { client, formats, icd: key }),
        choices,
        onChoiceChange: (topic, choice) =>
          setChoices((prev) => new Map(prev).set(topic, choice)),
      }
    : undefined;
  const topicListen = useTopicListen(device);
  const listed = topicListen.result.data?.topics ?? [];
  const entryOf = (topic: string) =>
    entries.find((e) => e.type === "plain" && e.topic === topic);
  const storedIn = (topic: string): icd.MessageKey[] =>
    ICD.Stored.messagesAt(device.properties.read, topic);
  const opened = new Set(
    icds.flatMap(({ messages }) => messages.map(({ key }) => key)),
  );
  // A whole pick sends, and a held topic reads the ICD of its entry.
  const searched =
    kind.whole === true
      ? []
      : listed.flatMap(({ topic }) => (entryOf(topic) == null ? storedIn(topic) : []));
  const holders = ICD.Stored.useHolders(searched.filter((m) => !opened.has(m)));
  const holds = (message: icd.MessageKey): boolean =>
    holders.icds.some(({ messages }) => messages.some(({ key }) => key === message));
  const searchingIn = (topic: string): boolean =>
    holders.searching &&
    entryOf(topic) == null &&
    storedIn(topic).some((m) => !opened.has(m) && !holds(m));
  const [readChoices, setReadChoices] = useState<Map<string, Choices>>(() => new Map());
  // The new documents of a read can read a held message: of an ICD that a form opens,
  // or that holds a message stored at their topic. A held topic keeps its ICD.
  const readingOf = ({ topic, shapes }: ListedTopic): Reading | undefined => {
    if (kind.whole === true || searchingIn(topic)) return undefined;
    const sources = shapes.map(({ source }) => source);
    if (!sources.every((s) => s != null)) return undefined;
    const stored = new Set(storedIn(topic));
    const chosen = readChoices.get(topic) ?? NO_CHOICES;
    const entry = entryOf(topic);
    if (entry?.type !== "plain") {
      const own = holders.icds.filter(({ messages }) =>
        messages.some(({ key }) => stored.has(key)),
      );
      return findReading(sources, stored, { icds: [...icds, ...own], home }, chosen);
    }
    const held = icds.find(({ key }) => key === entry.icd);
    if (held == null) return undefined;
    return findKinds(sources, stored, { icd: held, messages: entry.messages }, chosen);
  };
  const reads: Reads = {
    readingOf,
    searching: searchingIn,
    choices: readChoices,
    onChoiceChange: (topic, shape, choice) =>
      setReadChoices((prev) => {
        // The latest choice comes last, so it sets the ICD of the topic.
        const ofTopic = new Map(prev.get(topic));
        ofTopic.delete(shape);
        return new Map(prev).set(topic, ofTopic.set(shape, choice));
      }),
  };
  const targets = new Map<string, Map<string, Target>>();
  for (const topic of listed) {
    const pick = topicPicks.get(topic.topic);
    const reading = pick == null ? undefined : readingOf(topic);
    if (pick == null || reading == null) continue;
    const sources = topic.shapes.flatMap(({ source }) => source ?? []);
    const of = targetsOf(sources, reading, (shape) => pick.has(shape));
    if (of != null) targets.set(topic.topic, of);
  }
  const picks: Picks = {
    topics: topicPicks,
    tags: tagPicks,
    format,
    held,
    targets,
    defaults,
  };
  const planned = kind.create(picks, entries);
  const inputs = kind.inputsOf?.(planned) ?? NO_INPUTS;

  const disabledReasonOf = (extra: E[]) =>
    addDisabledReason?.([...planned, ...extra], holders.icds);
  const [queued, setQueued] = useState<{ extra: () => E[] } | null>(null);
  const waits = [...topicPicks.keys()].some(searchingIn);
  const add = (extra: () => E[]) => {
    if (waits) {
      setQueued({ extra });
      return;
    }
    const additions = [...planned, ...extra()];
    // A finished search can find an ICD that the user cannot edit.
    if (addDisabledReason?.(additions, holders.icds) != null) return;
    // An add refuses while a Default input spells no default, and focuses that input.
    const problem = ICD.Reuse.findProblem(kind.inputsOf?.(additions) ?? NO_INPUTS);
    if (problem != null) {
      const { topic, shape, pointer } = problem;
      setSelected(topic);
      if (!search.matches(topic, term.trim())) setTerm("");
      setFocus((prev) => ({
        topic,
        shape,
        pointer,
        request: (prev?.request ?? 0) + 1,
      }));
      return;
    }
    close(additions);
  };
  // An add that a search holds runs with the reading of the finished search.
  const waiting = queued != null && waits;
  useEffect(() => {
    if (queued == null || waiting) return;
    setQueued(null);
    add(queued.extra);
  }, [queued, waiting]);
  const promptTopic = Modals.useRename();
  const handleError = Status.useErrorHandler();
  // A topic added by name is named first, so a cancel creates no message.
  const addTopic = (name: string, create: (topic: string, picks: Picks) => E) =>
    handleError(async () => {
      const topic =
        name !== ""
          ? name
          : (
              await promptTopic({
                title: "Add topic",
                label: "Topic",
                action: "Add",
                icon: <Icon.Logo.MQTT />,
              })
            )?.trim();
      if (topic != null && topic !== "") add(() => [create(topic, picks)]);
    }, "Failed to add topic");

  const entryCount =
    kind.whole === true
      ? topicPicks.size
      : math.sum([...topicPicks.values()].map(countOf));
  const parts: string[] = [];
  const topics = pluralize("topic", topicPicks.size, true);
  if (kind.whole === true && entryCount > 0) parts.push(topics);
  else if (entryCount > 0)
    parts.push(`${pluralize("value", entryCount, true)} from ${topics}`);
  if (tagPicks.size > 0) parts.push(pluralize("Sparkplug B tag", tagPicks.size, true));
  const summary = parts.length === 0 ? null : `${parts.join(" and ")} selected`;

  return (
    <ICD.Picker.Root value={mode} className={CSS.B("mqtt-discover")}>
      <Modal.Header icon={<Icon.Logo.MQTT />}>{[kind.title, device.name]}</Modal.Header>
      <ICD.Picker.Bar>
        {createTopic != null && createTag != null && (
          <Select.Buttons<Mode> value={mode} onChange={setMode}>
            <Select.Item<Mode> itemKey="topics">Topics</Select.Item>
            <Select.Item<Mode> itemKey="sparkplug">Sparkplug B</Select.Item>
          </Select.Buttons>
        )}
      </ICD.Picker.Bar>
      {createTopic != null && (
        <ICD.Picker.Frame itemKey="topics" hint={hint}>
          <TopicPicker
            topics={topicListen}
            entries={entries}
            addByNameDisabledReason={(topic) =>
              disabledReasonOf([createTopic(topic, picks)])
            }
            whole={kind.whole}
            indexed={kind.indexed}
            unlistedHint={kind.unlistedHint}
            value={topicPicks}
            onChange={setTopicPicks}
            selected={selected}
            onSelect={select}
            term={term}
            onTermChange={setTerm}
            onAddByName={(name) => addTopic(name, createTopic)}
            held={heldPicker}
            reads={reads}
            defaults={
              kind.inputsOf == null
                ? undefined
                : {
                    texts: defaults,
                    inputs,
                    onChange: (topic, shape, pointer, text) =>
                      setDefaults((prev) =>
                        ICD.Reuse.withDefault(prev, topic, shape, pointer, text),
                      ),
                    focus,
                  }
            }
          >
            {kind.formatPickable === true && (
              <Flex.Box y empty className={CSS.BE("mqtt-discover", "format")}>
                <ICD.MessageFormatField
                  icdKey={format?.icd}
                  message={format?.message.key}
                  onChange={(icdKey, message) => setFormat({ icd: icdKey, message })}
                  formats={payload.FORMATS}
                  helpText={FORMAT_HELP}
                  padHelpText
                />
              </Flex.Box>
            )}
          </TopicPicker>
        </ICD.Picker.Frame>
      )}
      {createTag != null && (
        <ICD.Picker.Frame itemKey="sparkplug" hint={tagHint}>
          <TagPicker
            device={device}
            entries={entries}
            value={tagPicks}
            onChange={setTagPicks}
            addByNameDisabledReason={disabledReasonOf([createTag()])}
            onAddByName={() => add(() => [createTag()])}
          />
        </ICD.Picker.Frame>
      )}
      <ICD.Picker.Footer
        counts={[
          [noun, entryCount],
          [tagNoun, tagPicks.size],
        ]}
        idle={mode === "sparkplug" ? tagNoun : noun}
        disabledReason={disabledReasonOf([])}
        loading={queued != null}
        onAdd={() => add(() => [])}
        onCancel={() => close()}
      >
        {summary != null && (
          <Text.Text level="small" color={10}>
            {summary}
          </Text.Text>
        )}
      </ICD.Picker.Footer>
    </ICD.Picker.Root>
  );
};
