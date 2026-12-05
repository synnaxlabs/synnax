// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { Tree } from "@synnaxlabs/lyra/tree";
import {
  array,
  compare,
  id,
  type json,
  map,
  math,
  search,
  unique,
} from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactNode, useEffect, useState } from "react";

import { Device } from "@/feature/mqtt/device";
import type { Choices, Reading } from "@/feature/mqtt/task/discover/reuse";
import { pointerLabel, type Shape, shapesOf } from "@/feature/mqtt/task/entries";
import type { Leaf } from "@/feature/mqtt/task/leaves";
import { isSparkplugTopic } from "@/feature/mqtt/task/sparkplug";
import type { HeldEntry } from "@/feature/mqtt/task/types";
import { CSS } from "@/platform/css";
import { ICD } from "@/platform/icd";

const prettyPayload = (payload: string): string => {
  try {
    return JSON.stringify(JSON.parse(payload), null, 2);
  } catch {
    return payload;
  }
};

/** Turns "plant/line1" into the filter for everything under it. */
const toFilter = (scope: string): string => {
  const s = scope.trim().replace(/\/+$/, "");
  if (s === "") return "#";
  if (s.includes("#") || s.includes("+")) return s;
  return `${s}/#`;
};

/** A browsed topic with the shapes of its messages, parsed once per listen. */
export interface ListedTopic extends Omit<Device.KeyedTopic, "shapes"> {
  shapes: Shape[];
}

const NO_TOPICS: ListedTopic[] = [];

export interface Listing {
  /** Names the listen, so each one opens a fresh, fully expanded tree. */
  key: string;
  topics: ListedTopic[];
  truncated: boolean;
}

interface Folder {
  name: string;
  path: string;
  topic: ListedTopic | null;
  children: Folder[];
  /** Every topic at or under it. */
  topics: ListedTopic[];
}

const buildFolders = (topics: ListedTopic[]): Folder[] => {
  const root: Folder = { name: "", path: "", topic: null, children: [], topics: [] };
  for (const t of topics) {
    let node = root;
    const levels = t.topic.split("/");
    levels.forEach((name, i) => {
      const path = levels.slice(0, i + 1).join("/");
      let child = node.children.find((c) => c.path === path);
      if (child == null) {
        child = { name, path, topic: null, children: [], topics: [] };
        node.children.push(child);
      }
      node = child;
    });
    node.topic = t;
  }
  const finish = (nodes: Folder[]) => {
    nodes.sort(compare.by((n) => n.name));
    for (const n of nodes) {
      finish(n.children);
      n.topics = [
        ...(n.topic == null ? [] : [n.topic]),
        ...n.children.flatMap((c) => c.topics),
      ];
    }
  };
  finish(root.children);
  return root.children;
};

const byPath = (folders: Folder[], into = new Map<string, Folder>()) => {
  for (const f of folders) {
    into.set(f.path, f);
    byPath(f.children, into);
  }
  return into;
};

const toNodes = (folders: Folder[]): Tree.Node[] =>
  folders.map((f) => ({
    key: f.path,
    children: f.children.length === 0 ? undefined : toNodes(f.children),
  }));

/** Every level that holds deeper ones. */
const branchPaths = (topics: ListedTopic[]): string[] =>
  unique.unique(
    topics.flatMap(({ topic }) => {
      const levels = topic.split("/");
      return levels.slice(1).map((_, i) => levels.slice(0, i + 1).join("/"));
    }),
  );

/** The values picked from one shape of a topic. */
export interface ShapePick {
  shape: Shape;
  pointers: Set<string>;
  /** The pointer of the timestamp that indexes the picked values. */
  index?: string;
  /** The position of the held message that the pick extends. Absent for a new one. */
  read?: number;
}

/** The values picked from one topic, by the key of their shape. */
export type TopicPick = Map<string, ShapePick>;

export type TopicPicks = Map<string, TopicPick>;

/** The held messages that a topic picked whole can send. */
export interface Held {
  /** @returns the held messages that the messages of shape can send. */
  fitsOf: (shape: json.Shape) => ICD.Reuse.Fits;
  /** @returns whether field, of a held message of the ICD icd, sends the write time. */
  timed: (icd: icd.Key, field: icd.JSONField) => boolean;
  /** The message that the user chose for each topic. Null chooses a new message. */
  choices: Map<string, icd.MessageKey | null>;
  onChoiceChange: (topic: string, choice: icd.MessageKey | null) => void;
}

/** The held messages that the documents of new topics can read. */
export interface Reads {
  /** @returns what the shapes of topic read, or undefined when no held message can. */
  readingOf: (topic: ListedTopic) => Reading | undefined;
  /** @returns whether a search for the ICDs of the stored messages of topic runs. */
  searching: (topic: string) => boolean;
  /** The choices of each topic, by topic. */
  choices: Map<string, Choices>;
  onChoiceChange: (topic: string, shape: string, choice: icd.MessageKey | null) => void;
}

/** The Default inputs of the fields that an add creates. */
export interface Defaults {
  /** The text of each Default input, by topic. */
  texts: Map<string, ICD.Reuse.FieldDefaults>;
  /** The Default input of each field that the planned add creates, by topic. */
  inputs: Map<string, ICD.Reuse.Inputs>;
  onChange: (topic: string, shape: string, pointer: string, text: string) => void;
  /** Selects the topic of the input and focuses it. */
  focus: ICD.Reuse.Focus | null;
  /** Called when the user selects a topic, which then takes no focus. */
  onSelect: () => void;
}

/** The Default inputs of the fields of one topic. */
interface TopicDefaults {
  texts: ICD.Reuse.FieldDefaults;
  inputs?: ICD.Reuse.Inputs;
  onChange: (shape: string, pointer: string, text: string) => void;
  focus?: Omit<ICD.Reuse.Focus, "topic">;
}

/** @returns the pick of the shape that the most messages had, which sets a format. */
export const formatOf = (pick: TopicPick): ShapePick | undefined =>
  array.maxBy([...pick.values()], ({ shape }) => shape.count ?? 0);

/**
 * @returns the picks of a topic that each add a message, and the picks that extend each
 * held message, by its position.
 */
export const groupOf = (
  pick: TopicPick,
): { added: ShapePick[]; extended: Map<number, ShapePick[]> } => {
  const added: ShapePick[] = [];
  const extended = new Map<number, ShapePick[]>();
  for (const p of pick.values())
    if (p.read == null) added.push(p);
    else map.getOrInsert(extended, p.read, () => []).push(p);
  return { added, extended };
};

/** @returns the number of values that the picks of a topic add. */
export const countOf = (pick: TopicPick): number => {
  const { added, extended } = groupOf(pick);
  return (
    math.sum(added.map(({ pointers }) => pointers.size)) +
    math.sum(
      [...extended.values()].map(
        (picks) => new Set(picks.flatMap(({ pointers }) => [...pointers])).size,
      ),
    )
  );
};

/** What the task takes of one shape of a topic. */
interface ShapeTaken {
  /** The pointers that the message of the shape reads. */
  pointers: Set<string>;
  /** The position of the held message that the Core gives the shape's messages. */
  read?: number;
  /** Why a pick cannot take the values of the shape. */
  block?: ICD.Picker.Block;
}

/** What the task takes of each shape of a topic, by shape key. */
type TopicTaken = Map<string, ShapeTaken>;

/** What the task takes of each topic that it holds. */
type Taken = Map<string, TopicTaken>;

/**
 * @returns what the task takes of each topic: of each shape, the fields of the message
 * that the Core gives its documents.
 */
const takenBy = (
  entries: HeldEntry[],
  topics: ListedTopic[],
  whole: boolean,
): Taken => {
  const taken: Taken = new Map();
  for (const { topic, shapes } of topics) {
    const entry = entries.find((e) => e.type === "plain" && e.topic === topic);
    if (entry?.type !== "plain") continue;
    const takenOf = (shape: Shape): ShapeTaken => {
      // A target holds a whole topic, so one in the task takes all its values.
      if (whole) return { pointers: new Set(shape.leaves.map((l) => l.pointer)) };
      const sampled = shape.leaves.map((l) => ({
        ...l,
        sample: shape.samples.get(l.pointer) ?? "",
      }));
      const route = ICD.route(
        { fields: sampled, containers: shape.containers },
        entry.messages,
        ({ fields }) => fields.map(({ pointer }) => pointer),
      );
      const { message } = route;
      const pointers = new Set(message?.fields.map((f) => f.pointer));
      if (message == null) return { pointers, block: ICD.Picker.blockOf(route) };
      return { pointers, read: entry.messages.indexOf(message) };
    };
    taken.set(topic, new Map(shapes.map((s) => [s.key, takenOf(s)])));
  }
  return taken;
};

/**
 * @returns the pointer of the timestamp that a pick of the shape takes with it. A topic
 * whose message in the task has fields keeps the index of its read.
 * @param taken - The pointers that the topic of the shape takes.
 */
const indexOf = ({ index }: Shape, taken: ShapeTaken | undefined, indexed: boolean) =>
  indexed && (taken?.pointers.size ?? 0) === 0 ? index : undefined;

/**
 * @returns the index that a pick takes only with other values. A topic whose only value
 * is its index, such as a heartbeat, can pick the index alone.
 */
const lockedIndex = (leaves: Leaf[], index?: string): string | undefined =>
  leaves.length > 1 ? index : undefined;

/** @returns the leaves of the shape that a pick can take. */
const freeLeaves = (
  shape: Shape,
  taken: ShapeTaken | undefined,
  indexed: boolean,
): Leaf[] => {
  if (taken?.block != null) return [];
  const index = lockedIndex(shape.leaves, indexOf(shape, taken, indexed));
  return shape.leaves.filter(
    (l) => l.pointer !== index && taken?.pointers.has(l.pointer) !== true,
  );
};

/**
 * @returns a pick of each free leaf of each shape of the topic.
 * @param taken - What the task takes of the topic.
 */
const defaultPick = (
  { shapes }: ListedTopic,
  taken: TopicTaken | undefined,
  indexed: boolean,
): TopicPick => {
  const pick: TopicPick = new Map();
  for (const shape of shapes) {
    const own = taken?.get(shape.key);
    const pointers = new Set(freeLeaves(shape, own, indexed).map((l) => l.pointer));
    if (pointers.size > 0)
      pick.set(shape.key, {
        shape,
        pointers,
        index: indexOf(shape, own, indexed),
        read: own?.read,
      });
  }
  return pick;
};

/** @returns each topic that has free values, with a pick of them. */
const pickableOf = (
  topics: ListedTopic[],
  taken: Taken,
  indexed: boolean,
): [ListedTopic, TopicPick][] =>
  topics.flatMap((t) => {
    const free = defaultPick(t, taken.get(t.topic), indexed);
    return free.size === 0 ? [] : [[t, free]];
  });

/** @returns whether picks hold each free value. A whole pick holds all of its topic. */
const allPicked = (
  pickable: [ListedTopic, TopicPick][],
  picks: TopicPicks,
  whole: boolean,
): boolean =>
  pickable.length > 0 &&
  pickable.every(([t, free]) => {
    const pick = picks.get(t.topic);
    return pick != null && (whole || countOf(pick) === countOf(free));
  });

const toItem = (
  { name, path, topic, topics }: Folder,
  picks: TopicPicks,
  taken: Taken,
  whole: boolean,
  indexed: boolean,
): ICD.Picker.TreeItem => {
  const pickable = pickableOf(topics, taken, indexed);
  const all = allPicked(pickable, picks, whole);
  const values = whole
    ? topics.filter((t) => picks.has(t.topic)).length
    : math.sum(topics.map((t) => countOf(picks.get(t.topic) ?? new Map())));
  let meta = "";
  if (values > 0) meta = `${values} selected`;
  else if (topic != null && taken.has(topic.topic)) meta = "In task";
  else if (topic == null) meta = String(topics.length);
  let picked: ICD.Picker.TreeItem["picked"] = "none";
  if (all) picked = "all";
  else if (values > 0) picked = "some";
  return {
    key: path,
    name: name === "" ? "(empty level)" : name,
    meta,
    picked,
    disabled: pickable.length === 0,
    folder: topic == null,
  };
};

const toItems = (
  folders: Folder[],
  picks: TopicPicks,
  taken: Taken,
  whole: boolean,
  indexed: boolean,
  into: ICD.Picker.TreeItem[] = [],
): ICD.Picker.TreeItem[] => {
  for (const f of folders) {
    into.push(toItem(f, picks, taken, whole, indexed));
    toItems(f.children, picks, taken, whole, indexed, into);
  }
  return into;
};

/** @returns the title of the group of a shape, such as "Messages that have /temp". */
const titleOf = ({ present }: Shape): string =>
  present == null ? "Messages" : `Messages that have ${present}`;

interface TopicValuesProps {
  topic: ListedTopic;
  value: TopicPick;
  /** What the task takes of the topic. */
  taken: TopicTaken | undefined;
  indexed: boolean;
  whole: boolean;
  held?: Held;
  /** What the shapes of the topic read, by position, when a held message can. */
  reading?: Reading;
  /** Whether a search for the ICDs that the shapes can read runs. */
  searching?: boolean;
  choices?: Choices;
  onChoiceChange?: (shape: string, choice: icd.MessageKey | null) => void;
  onChange: (value: TopicPick) => void;
  defaults?: TopicDefaults;
}

const NO_CHOICES: Choices = new Map();

const NO_TEXTS: ICD.Reuse.FieldDefaults = new Map();

const TopicValues = ({
  topic,
  value,
  taken,
  indexed,
  whole,
  held,
  reading,
  searching = false,
  choices = NO_CHOICES,
  onChoiceChange,
  onChange,
  defaults,
}: TopicValuesProps) => {
  const [raw, setRaw] = useState(false);
  const { shapes } = topic;
  // Shapes can share a pointer, so the key of a value holds the position of its shape.
  const keyOf = (shape: number, pointer: string) => `${shape}${pointer}`;
  const located = new Map<string, [shape: string, pointer: string]>();
  const free = defaultPick(topic, taken, indexed);
  // A whole pick writes the fields of one shape alone.
  const sent = whole ? formatOf(free)?.shape : undefined;
  const format = shapes.length > 1 ? sent : undefined;
  const fits =
    held == null || sent?.source == null ? undefined : held.fitsOf(sent.source);
  const choice = held?.choices.get(topic.topic);
  const option = fits == null ? undefined : ICD.Reuse.chosenOf(fits, choice);
  const heldFields = ICD.jsonFields(option?.fit.message);
  const sentNote = (pointer: string): string | undefined => {
    if (held == null || option == null) return undefined;
    const { fit } = option;
    if (fit.missing.includes(pointer)) return `Adds to ${fit.message.name}`;
    const field = heldFields.find((f) => f.pointer === pointer);
    if (field != null && held.timed(option.icd, field)) return "Sends the write time";
    return undefined;
  };
  const groups = shapes.map((shape, i): ICD.Picker.ValueGroup => {
    const own = taken?.get(shape.key);
    const block = own?.block;
    const locked = lockedIndex(shape.leaves, indexOf(shape, own, indexed));
    let note = block?.note;
    if (note == null && searching) note = ICD.Reuse.SEARCHING;
    if (note == null && shape === format) note = "Used for the format";
    let control: ReactNode;
    const resolved = reading?.resolved[i];
    const readFit = resolved?.option?.fit;
    if (resolved != null && reading != null) {
      const shapeChoice = choices.get(shape.key);
      if (resolved.movedWith != null)
        note = `Moved with ${titleOf(shapes[resolved.movedWith])}`;
      else if (resolved.option == null && shapeChoice !== null)
        note = ICD.Reuse.fitsNote(resolved.tied) ?? note;
      const options = reading.options[i];
      if (options.length > 0)
        control = (
          <ICD.Reuse.MessageSelect
            title={shapes.length > 1 ? titleOf(shape) : topic.topic}
            options={options}
            value={readFit?.message.key}
            onChange={(next) => onChoiceChange?.(shape.key, next)}
          />
        );
    }
    if (shape === sent && fits != null && held != null) {
      if (option == null && choice !== null)
        note = ICD.Reuse.fitsNote(fits.tied) ?? note;
      if (fits.options.length > 0)
        control = (
          <ICD.Reuse.MessageSelect
            title={topic.topic}
            options={fits.options}
            value={option?.fit.message.key}
            onChange={(next) => held.onChoiceChange(topic.topic, next)}
          />
        );
    }
    return {
      title:
        shapes.length > 1 || note != null || control != null
          ? titleOf(shape)
          : undefined,
      note,
      control,
      dimmed: format != null && shape !== format,
      values: shape.leaves.map((l): ICD.Picker.Value => {
        let lock: ICD.Picker.Lock | undefined;
        if (block != null) lock = block.lock;
        else if (l.pointer === locked) lock = ICD.Picker.INDEX;
        else if (own?.pointers.has(l.pointer) === true) lock = ICD.Picker.TAKEN;
        const notes =
          shape === sent
            ? [sentNote(l.pointer)]
            : [
                readFit?.missing.includes(l.pointer) === true
                  ? `Adds to ${readFit.message.name}`
                  : undefined,
                !whole && l.optional ? "Missing from some messages" : undefined,
              ];
        const key = keyOf(i, l.pointer);
        located.set(key, [shape.key, l.pointer]);
        const shown: ICD.Picker.Value = {
          key,
          name: pointerLabel(l.pointer),
          sample: shape.samples.get(l.pointer) ?? null,
          dataType: ICD.VALUE_TYPES[whole ? l.kind : ICD.readKind(l)],
          lock,
        };
        const note = notes.filter((n) => n != null).join(" · ");
        if (note !== "") shown.note = note;
        const input = defaults?.inputs?.get(shape.key);
        if (input?.has(l.pointer) === true) {
          shown.default =
            (defaults?.texts ?? NO_TEXTS).get(shape.key)?.get(l.pointer) ?? "";
          const problem = input.get(l.pointer);
          if (problem != null) shown.problem = problem;
        }
        return shown;
      }),
    };
  });
  const picked = shapes.flatMap((shape, i) =>
    [...(value.get(shape.key)?.pointers ?? [])].map((p) => keyOf(i, p)),
  );
  const focus = defaults?.focus;
  const focused = shapes.findIndex(({ key }) => key === focus?.shape);
  const handleChange = (keys: string[]) => {
    const keyed = new Set(keys);
    const next: TopicPick = new Map();
    shapes.forEach((shape, i) => {
      const pointers = new Set(
        shape.leaves.map((l) => l.pointer).filter((p) => keyed.has(keyOf(i, p))),
      );
      const own = taken?.get(shape.key);
      const index = indexOf(shape, own, indexed);
      if (pointers.size > 0)
        next.set(shape.key, { shape, pointers, index, read: own?.read });
    });
    onChange(next);
  };
  // The tree alone picks a whole topic.
  const pickAll = whole
    ? {}
    : {
        free: countOf(free),
        picked: picked.length,
        onPickAll: () => onChange(free),
        onClear: () => onChange(new Map()),
      };
  return (
    <>
      <ICD.Picker.PaneHeader
        title={topic.topic}
        note={topic.retained ? "Retained" : undefined}
        {...pickAll}
      />
      <ICD.Picker.Values
        noun="Field"
        groups={groups}
        value={picked}
        onChange={whole ? undefined : handleChange}
        onDefaultChange={
          defaults == null
            ? undefined
            : (key, text) => {
                const value = located.get(key);
                if (value == null) throw new Error(`No value has the key ${key}`);
                defaults.onChange(...value, text);
              }
        }
        focus={
          focus == null || focused < 0
            ? undefined
            : { key: keyOf(focused, focus.pointer), request: focus.request }
        }
      />
      <Flex.Box y align="start" className={CSS.BE("mqtt-discover", "raw")}>
        <Button.Button variant="text" size="small" onClick={() => setRaw((r) => !r)}>
          {raw ? <Icon.Caret.Bottom /> : <Icon.Caret.Right />}
          Raw payload
        </Button.Button>
        {raw && (
          <pre className={CSS.BE("mqtt-discover", "raw-text")}>
            {prettyPayload(topic.payload)}
          </pre>
        )}
      </Flex.Box>
    </>
  );
};

const NOTHING_PUBLISHED =
  "Nothing published while Synnax listened. Add a rarely published topic by name.";

// Two folders of topics.
const SKELETON: ICD.Picker.SkeletonItem[] = [
  [0, "12ch"],
  [1, "17ch"],
  [1, "10ch"],
  [1, "14ch"],
  [0, "11ch"],
  [1, "16ch"],
  [1, "10ch"],
];

/** A listen to the topics that the broker of a device publishes. */
export interface TopicListen extends Pick<
  ICD.Picker.UseListenReturn<Listing, never>,
  "result" | "listen"
> {
  /** The level that the listen lists topics under. Empty lists every topic. */
  scope: string;
  setScope: (scope: string) => void;
}

/** Listens to the topics that the broker of device publishes. */
export const useTopicListen = (device: Device.Device): TopicListen => {
  const [scope, setScope] = useState("");
  const { result, listen } = ICD.Picker.useListen<Listing>(
    async (client) => {
      const r = await Device.browseTopics(client, device, toFilter(scope));
      const topics = r.topics
        // Sparkplug B payloads are not JSON. They have a tab of their own.
        .filter((t) => !isSparkplugTopic(t.topic))
        .map((t) => ({ ...t, shapes: shapesOf(t) }));
      return { key: id.create(), topics, truncated: r.truncated };
    },
    { message: "Failed to list topics", name: device.name },
    [device, scope],
  );
  return { result, listen, scope, setScope };
};

export interface TopicPickerProps {
  /** The listen whose topics the picker lists. */
  topics: TopicListen;
  /** What the task holds now. */
  entries: HeldEntry[];
  /** Each pick is a whole topic, and a topic that the task holds takes none. */
  whole?: boolean;
  /** A pick of a topic that the task does not read takes its index too. */
  indexed?: boolean;
  /** Says why the list can miss a topic. Set, adding a topic by name comes first. */
  unlistedHint?: string;
  value: TopicPicks;
  onChange: (value: TopicPicks) => void;
  onAddByName: (topic: string) => void;
  /**
   * @returns why adding topic by name is off, or undefined when it is on. Topic is ""
   * until the user names it.
   */
  addByNameDisabledReason?: (topic: string) => string | undefined;
  /** Shows at the foot of the list, such as a field that every pick shares. */
  children?: ReactNode;
  /** Set, a topic picked whole can send a held message that its pane picks. */
  held?: Held;
  /** Set, the documents of a new topic can read a held message that its pane picks. */
  reads?: Reads;
  /** Set, a field that some documents lack takes a Default input in its pane. */
  defaults?: Defaults;
}

/** Lists the topics the broker publishes, and the fields of the one selected. */
export const TopicPicker = ({
  topics: { result, listen, scope, setScope },
  entries,
  whole = false,
  indexed = false,
  unlistedHint,
  value,
  onChange,
  onAddByName,
  addByNameDisabledReason,
  children,
  held,
  reads,
  defaults,
}: TopicPickerProps) => {
  const [term, setTerm] = useState("");
  const [scopeDraft, setScopeDraft] = useState(scope);
  const [selected, setSelected] = useState<string | null>(null);
  const listing = result.data;
  const topics = listing?.topics ?? NO_TOPICS;
  const focus = defaults?.focus;
  // Each request selects the topic of its input, and shows it in the tree.
  useEffect(() => {
    if (focus == null) return;
    setSelected(focus.topic);
    if (!search.matches(focus.topic, term.trim())) setTerm("");
  }, [focus?.request]);
  const select = (topic: string) => {
    setSelected(topic);
    defaults?.onSelect();
  };

  const taken = takenBy(entries, topics, whole);
  // A whole pick is its topic as last heard, so each listing picks it again.
  useEffect(() => {
    if (!whole) return;
    const listed = topics.filter((t) => value.has(t.topic));
    if (listed.length === 0) return;
    const next = new Map(value);
    for (const t of listed)
      next.set(t.topic, defaultPick(t, taken.get(t.topic), indexed));
    onChange(next);
  }, [listing]);
  const trimmed = term.trim();
  const visible = topics.filter((t) => search.matches(t.topic, trimmed));
  const folders = buildFolders(visible);
  const paths = byPath(folders);
  const nodes = toNodes(folders);
  const items = toItems(folders, value, taken, whole, indexed);
  const initialExpanded = branchPaths(topics);
  const active = selected ?? topics[0]?.topic ?? null;
  const activeTopic = topics.find((t) => t.topic === active) ?? null;

  const handlePick = (path: string) => {
    const folder = paths.get(path);
    if (folder == null) throw new Error(`No topic level at ${path}`);
    const pickable = pickableOf(folder.topics, taken, indexed);
    const all = allPicked(pickable, value, whole);
    const next = new Map(value);
    for (const [t, free] of pickable)
      if (all) next.delete(t.topic);
      else next.set(t.topic, free);
    onChange(next);
    if (folder.topic != null) select(folder.path);
  };

  let tree: ReactNode;
  if (listing != null)
    tree = (
      <ICD.Picker.Tree
        key={listing.key}
        nodes={nodes}
        items={items}
        initialExpanded={initialExpanded}
        active={active}
        onActivate={select}
        onPick={handlePick}
        emptyContent={
          <ICD.Picker.Notice
            message={
              trimmed === "" ? NOTHING_PUBLISHED : `No topic matches “${trimmed}”.`
            }
          />
        }
      />
    );
  else if (result.variant === "loading")
    tree = <ICD.Picker.TreeSkeleton items={SKELETON} />;
  else tree = <Status.Summary center status={result.status} />;

  const loading = result.variant === "loading";
  let statusText = pluralize("topic", topics.length, true);
  if (loading) statusText = Device.LISTENING;
  else if (listing?.truncated === true) statusText += ", list is full";

  let pane: ReactNode;
  if (activeTopic != null)
    pane = (
      <TopicValues
        key={activeTopic.topic}
        topic={activeTopic}
        value={value.get(activeTopic.topic) ?? new Map()}
        taken={taken.get(activeTopic.topic)}
        indexed={indexed}
        whole={whole}
        held={held}
        reading={reads?.readingOf(activeTopic)}
        searching={reads?.searching(activeTopic.topic)}
        choices={reads?.choices.get(activeTopic.topic)}
        onChoiceChange={(shape, choice) =>
          reads?.onChoiceChange(activeTopic.topic, shape, choice)
        }
        onChange={(pick) => {
          const next = new Map(value);
          if (pick.size === 0) next.delete(activeTopic.topic);
          else next.set(activeTopic.topic, pick);
          onChange(next);
        }}
        defaults={
          defaults == null
            ? undefined
            : {
                texts: defaults.texts.get(activeTopic.topic) ?? NO_TEXTS,
                inputs: defaults.inputs.get(activeTopic.topic),
                onChange: (shape, pointer, text) =>
                  defaults.onChange(activeTopic.topic, shape, pointer, text),
                focus: focus?.topic === activeTopic.topic ? focus : undefined,
              }
        }
      />
    );
  else if (listing == null && loading) pane = <ICD.Picker.PaneSkeleton noun="Field" />;
  else pane = <ICD.Picker.Notice message="Select a topic to see what it sends." />;

  const addByName = (
    <ICD.Picker.SideAction
      hint={unlistedHint}
      disabledReason={addByNameDisabledReason?.(trimmed)}
      onClick={() => onAddByName(trimmed)}
    >
      {trimmed === "" ? "Add a topic by name" : `Add “${trimmed}” as a topic`}
    </ICD.Picker.SideAction>
  );

  return (
    <>
      <ICD.Picker.Status
        duration={Device.BROWSE_DURATION}
        status={statusText}
        loading={loading}
        onListen={listen}
      />
      <ICD.Picker.Side>
        {unlistedHint != null && addByName}
        <ICD.Picker.Search
          value={term}
          onChange={setTerm}
          placeholder="Search topics"
        />
        <ICD.Picker.SideList>{tree}</ICD.Picker.SideList>
        {(listing?.truncated === true || scope !== "") && (
          <Flex.Box y gap="small" className={CSS.BE("mqtt-discover", "scope")}>
            <Text.Text level="small" color={9}>
              Only list topics under
            </Text.Text>
            <Flex.Box x gap="small">
              <Input.Text
                value={scopeDraft}
                onChange={setScopeDraft}
                size="small"
                placeholder="plant/line1"
              />
              <Button.Button
                variant="outlined"
                size="small"
                onClick={() => setScope(scopeDraft.trim())}
              >
                Listen
              </Button.Button>
            </Flex.Box>
          </Flex.Box>
        )}
        {unlistedHint == null && addByName}
        {children}
      </ICD.Picker.Side>
      <ICD.Picker.Pane>{pane}</ICD.Picker.Pane>
    </>
  );
};
