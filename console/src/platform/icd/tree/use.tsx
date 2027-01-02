// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Tree } from "@synnaxlabs/lyra/tree";
import { ICD } from "@synnaxlabs/pluto";
import { deep, id, map, type payload, type record, unique, uuid } from "@synnaxlabs/x";
import type {
  Dispatch,
  FC,
  ReactElement,
  ReactNode,
  RefObject,
  SetStateAction,
} from "react";

import { MessageLabel, ReadCheckbox } from "@/platform/icd/Bindings";
import { MessageMark, problemOf, useRequiredIdentifier } from "@/platform/icd/Details";
import { copyName } from "@/platform/icd/fieldNames";
import { createMessageField } from "@/platform/icd/Fields";
import {
  formatOf,
  type Formats,
  heldMessage,
  useFormats,
} from "@/platform/icd/Formats";
import { type Move, moveOf, MoveToFolder } from "@/platform/icd/MoveToFolder";
import { createPayload, createSiblingPayload } from "@/platform/icd/payload";
import {
  type Field,
  fieldsPath,
  givesTime,
  isReadable,
  moveBindings,
  type ReadSource,
  type TreeField,
  treeFieldOf,
  withoutField,
  withRead,
  withTime,
} from "@/platform/icd/read";
import { removeMade } from "@/platform/icd/sources";
import {
  fieldKey,
  type FieldNode,
  initialExpanded,
  type InitialSource,
  messageKey,
  type MessageNode,
  type Node,
  type SourceNode,
} from "@/platform/icd/tree/nodes";
import { useStructure } from "@/platform/icd/tree/structure";
import { useDeleteItem } from "@/platform/icd/tree/useDeleteItem";
import { useInheritFolders } from "@/platform/icd/useInheritFolders";
import { Task } from "@/platform/task";

/** A source of a read task, such as a topic or a record, in the task's form. */
export interface Source extends record.Keyed<string> {
  disabled: boolean;
}

/** @returns the fields of a message of an open ICD that a task takes. */
const fieldsOf = (
  formats: Formats,
  icdKey: icd.Key,
  message: icd.MessageKey,
): Field[] => heldMessage(formats, icdKey, message)?.payload.fields ?? [];

interface Index {
  nodes: Tree.Node[];
  byKey: Map<string, Node>;
  /** The key of each group. */
  groups: Set<string>;
}

/** A list of sources of the task, and the key of its group, or null with no groups. */
type List<S extends Source> = [string | null, deep.Target<S[]>];

/** Each source key with the message and shown fields of each read, or null for none. */
type Sources = [string, [icd.MessageKey, TreeField[]][] | null][];

/** The sources of each list, by the key of its group. */
type Structure = [string | null, Sources][];

/**
 * The sources of the task as tree nodes, under the node of their group when they have
 * one. A source holds the fields of its message, or a node for each message when it
 * reads several. A source that reads no messages stands alone. The time field stays
 * hidden, as the timestamp section edits it.
 */
const useIndex = <S extends Source>(
  lists: () => List<S>[],
  sourceOf: (source: S) => ReadSource | null,
  formats: Formats,
): Index => {
  const { get } = Form.useContext();
  const structure = useStructure(formats, (): Structure =>
    lists().map(([group, sources]): Structure[number] => [
      group,
      get(sources).value.map((s): Sources[number] => {
        const source = sourceOf(s);
        return [
          s.key,
          source == null
            ? null
            : source.messages.map(({ message, time }) => [
                message,
                fieldsOf(formats, source.icd, message)
                  .filter(({ key }) => key !== time)
                  .map(treeFieldOf),
              ]),
        ];
      }),
    ]),
  );
  const byKey = new Map<string, Node>();
  const groups = new Set<string>();
  const sourceNode = ([source, reads]: Sources[number]): Tree.Node => {
    byKey.set(source, { kind: "source", source });
    if (reads == null) return { key: source };
    const fieldNodes = (
      read: number,
      message: icd.MessageKey,
      fields: TreeField[],
    ): Tree.Node[] =>
      fields.map((field) => {
        const key = fieldKey(source, message, field.key);
        byKey.set(key, { kind: "field", source, read, field });
        return { key };
      });
    if (reads.length === 1)
      return { key: source, children: fieldNodes(0, ...reads[0]) };
    const children = reads.map(([message, fields], read): Tree.Node => {
      const key = messageKey(source, message);
      byKey.set(key, { kind: "message", source, read });
      return { key, children: fieldNodes(read, message, fields) };
    });
    return { key: source, children };
  };
  const nodes = structure.flatMap(([group, sources]): Tree.Node[] => {
    const children = sources.map(sourceNode);
    if (group == null) return children;
    groups.add(group);
    return [{ key: group, children }];
  });
  return { nodes, byKey, groups };
};

/** @returns the bad messages of the sources, named for the line under the tree. */
const useProblems = <S extends Source>(
  lists: () => List<S>[],
  { sourceOf, nameOf }: Pick<BaseArgs<S>, "sourceOf" | "nameOf">,
  formats: Formats,
): Task.Views.TreeProblem[] => {
  const { get } = Form.useContext();
  const identifier = useRequiredIdentifier();
  return useStructure(formats, () =>
    lists()
      .flatMap(([, list]) => get(list).value)
      .flatMap((s, i) => {
        const source = sourceOf(s);
        if (source == null) return [];
        const sourceName = nameOf(s) || `Row ${i + 1}`;
        const several = source.messages.length > 1;
        return source.messages.flatMap(({ message: key }) => {
          const message = heldMessage(formats, source.icd, key) ?? null;
          const problem = problemOf({ message, identifier });
          if (problem == null) return [];
          return {
            key: messageKey(s.key, key),
            name:
              several && message != null ? `${sourceName} ${message.name}` : sourceName,
            message: problem.message,
          };
        });
      }),
  );
};

interface MessageItemProps extends Tree.ItemRenderProps<string> {
  path: deep.Path<ReadSource>;
  read: number;
}

const MessageItem = ({ path, read, ...props }: MessageItemProps) => {
  const icdKey = Form.useFieldValue(path.icd);
  const message = Form.useFieldValue(path.messages[read].message);
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={<MessageLabel path={path} read={read} />}
    >
      <MessageMark icdKey={icdKey} messages={[message]} />
    </Task.Views.TreeGroupItem>
  );
};

interface FieldItemProps extends Tree.ItemRenderProps<string> {
  path: deep.Path<ReadSource>;
  node: FieldNode;
  onChange: (on: boolean) => void;
  tareable: boolean;
}

const FieldItem = ({
  path,
  node: { read, field },
  onChange,
  tareable,
  ...props
}: FieldItemProps) => {
  const bindingsPath = path.messages[read].bindings;
  const bindings = Form.useFieldValue(bindingsPath);
  const sourceOff = Form.useFieldValue(path.disabled);
  const i = bindings.findIndex(({ field: key }) => key === field.key);
  return (
    <Task.Views.TreeFieldItem
      {...props}
      label={field.name}
      emptyLabel="Unnamed field"
      channel={i < 0 ? null : bindingsPath[i].channel}
      off={i < 0}
      skipped={i < 0 || sourceOff}
    >
      {tareable && (
        <Task.TareButton
          channel={i < 0 ? 0 : bindings[i].channel}
          disabled={sourceOff}
        />
      )}
      <ReadCheckbox bindings={bindingsPath} field={field} onChange={onChange} />
    </Task.Views.TreeFieldItem>
  );
};

/** The groups of the sources of a task, such as topics that hold records. */
interface Groups<G extends record.Keyed<string>, S extends Source> {
  /** The groups of the task in its form. */
  path: deep.Target<G[]>;
  /** @returns the path of the sources of a group. */
  sourcesOf: (group: string) => deep.Target<S[]>;
  /** Renders the tree item of a group. */
  Item: FC<Tree.ItemRenderProps<string>>;
}

/** Where the sources of a task are in its form: in one list, or in groups. */
type Layout<G extends record.Keyed<string>, S extends Source> =
  | { sources: deep.Target<S[]>; groups?: never }
  | { groups: Groups<G, S>; sources?: never };

interface BaseArgs<S extends Source> {
  /** @returns the source as one that reads ICD messages, or null when it reads none. */
  sourceOf: (source: S) => ReadSource | null;
  /** @returns the path of a source that reads ICD messages. */
  pathOf: (key: string) => deep.Path<ReadSource>;
  /**
   * @returns the name of a source in the line under the tree, or "" for none. It holds
   * the name of the group too, because the group can be closed.
   */
  nameOf: (source: S) => string;
  /** Renders the tree item of a source. */
  SourceItem: FC<Tree.ItemRenderProps<string>>;
  /** @returns the move of the channel of a source that reads no ICD messages. */
  sourceMove?: (key: string) => Move;
  /** The fields with float channels can tare while the task runs. */
  tareable?: boolean;
  /** @returns a name for a new message of a source that no message in held has. */
  messageName: (source: string, held: icd.Message[]) => string;
  /**
   * @returns the payload of a new message of a source that reads no message its ICD
   * holds. Defaults to a JSON payload with no fields.
   */
  fallbackPayload?: () => icd.Payload;
  /**
   * The key of each message that the task made. The hook adds each message it makes.
   */
  made: RefObject<Set<string>>;
  /** The key of each selected tree item. */
  selected: string[];
  onSelect: Dispatch<SetStateAction<string[]>>;
  expanded: string[];
  onExpand: Dispatch<SetStateAction<string[]>>;
  /** The tree, which takes focus after an add selects a new message or field. */
  treeRef: RefObject<HTMLDivElement | null>;
}

export type UseArgs<
  S extends Source,
  G extends record.Keyed<string> = record.Keyed<string>,
> = BaseArgs<S> & Layout<G, S>;

export interface UseReturn {
  tree: Tree.UseReturn<string> & Pick<Task.Views.TreeListProps, "problems">;
  handleSelect: Tree.TreeProps<string, record.Keyed<string>>["onSelect"];
  contextMenu: (props: Menu.ContextMenuMenuProps) => ReactElement;
  renderItem: (props: Tree.ItemRenderProps<string>) => ReactElement;
  /** The first selected node, unless it is a group. */
  current?: Node;
  /** The key of the first selected node, when it is a group. */
  currentGroup?: string;
  /** Adds a field to a message of a source and to its ICD, reads it, and selects it. */
  addField: (source: string, read: number) => void;
  /**
   * Starts reading fields of a message of a source, with time as its time field when it
   * is given. A new channel goes in the folder of the selected field of the message, or
   * else of the last field that is on.
   */
  readFields: (
    source: string,
    read: number,
    fields: icd.FieldKey[],
    time?: icd.FieldKey,
  ) => void;
  /**
   * Adds a message with no fields to a source and to its ICD, in the format of the
   * source's other messages. A text message splits on their delimiter, and has an empty
   * prefix for the user to fill in. A JSON match has the type of the source's other
   * matches. A value match tests their pointer, so the messages tell payloads apart. A
   * present match has an empty pointer for the user to fill in.
   */
  addMessage: (source: string) => void;
  /**
   * Makes a source that reads one message read a message of any ICD, and each field of
   * it that the Core can read. When the message has one timestamp field, and that
   * field has no constant default, the source takes its time from it. The message that
   * the source read leaves its ICD when the task made it, it has no fields, and no
   * other source reads it. `made` holds only the messages made while the form is open,
   * so after a reload or a reopened tab, an empty message stays.
   */
  setMessage: (source: string, icdKey: icd.Key, message: icd.Message) => void;
  /**
   * Adds a message of the format with no fields to the ICD of a source that reads one
   * message, and makes the source read it, as setMessage does. It takes the name that
   * addMessage gives.
   */
  setNewMessage: (source: string, format: payload.Format) => void;
}

/**
 * The tree of the sources of a read task, with each message and field that they read.
 * It edits the ICDs of the sources through their open forms, so call it inside
 * {@link WithFormats} with the ICD of each source. Source keys must be unique across
 * groups.
 */
export const use = <
  S extends Source,
  G extends record.Keyed<string> = record.Keyed<string>,
>({
  sourceOf,
  nameOf,
  pathOf,
  SourceItem,
  sourceMove,
  tareable = false,
  messageName,
  fallbackPayload = () => createSiblingPayload([], "json"),
  made,
  selected,
  onSelect,
  expanded,
  onExpand,
  treeRef,
  ...layout
}: UseArgs<S, G>): UseReturn => {
  const ctx = Form.useContext();
  const formats = useFormats();
  const deleteItem = useDeleteItem();
  const inheritFolder = Task.useInheritFolder();
  const inheritFolders = useInheritFolders();
  const { groups: grouping } = layout;
  const lists = (): List<S>[] =>
    grouping == null
      ? [[null, layout.sources]]
      : ctx
          .get(grouping.path)
          .value.map(({ key }): List<S> => [key, grouping.sourcesOf(key)]);
  const all = (): S[] => lists().flatMap(([, list]) => ctx.get(list).value);
  const listOf = (source: string): deep.Target<S[]> => {
    const found = lists().find(([, list]) =>
      ctx.get(list).value.some(({ key }) => key === source),
    );
    if (found == null) throw new Error(`No list of the task holds source ${source}`);
    return found[1];
  };
  const { nodes, byKey, groups } = useIndex(lists, sourceOf, formats);
  const problems = useProblems(lists, { sourceOf, nameOf }, formats);
  const tree = Tree.use({
    nodes,
    selected,
    onSelectedChange: onSelect,
    expanded,
    onExpandedChange: onExpand,
    toggleOn: "caret",
  });
  const disabledPath = (source: string) =>
    deep.widen<Source[]>(listOf(source))[source].disabled;
  /** @returns the field of a read of a source, as its message format holds it. */
  const fullField = (source: string, r: number, key: icd.FieldKey): Field => {
    const { icd: icdKey, messages } = ctx.get(pathOf(source)).value;
    const { message } = messages[r];
    const field = fieldsOf(formats, icdKey, message).find((f) => f.key === key);
    if (field == null) throw new Error(`Message ${message} has no field ${key}`);
    return field;
  };
  const [first] = selected;
  const current = first == null ? undefined : byKey.get(first);
  const readFields: UseReturn["readFields"] = (source, r, fields, time) => {
    const path = pathOf(source).messages[r];
    const { value } = ctx.get(path);
    const timed = time == null || time === value.time ? value : withTime(value, time);
    const next = fields.reduce((m, key) => withRead(m, key, true), timed);
    if (next === value) return;
    const beside =
      current?.kind === "field" && current.source === source && current.read === r
        ? current.field.key
        : undefined;
    ctx.set(path, inheritFolders(value, next, beside));
  };
  /** Starts or stops reading a field of a message. */
  const read = (source: string, r: number, field: TreeField, on: boolean) => {
    if (on) {
      if (field.readable) readFields(source, r, [field.key]);
      return;
    }
    const path = pathOf(source).messages[r];
    const { value } = ctx.get(path);
    const next = withRead(value, field.key, false);
    if (next !== value) ctx.set(path, next);
  };

  const addMessage = (sourceKey: string) => {
    const path = pathOf(sourceKey);
    const source = ctx.get(path).value;
    const form = formatOf(formats, source.icd);
    const held = form.value().messages;
    const siblings = source.messages
      .map(({ message }) => held.find(({ key }) => key === message)?.payload)
      .filter((p) => p != null);
    const message: icd.Message = {
      key: uuid.create(),
      name: messageName(sourceKey, held),
      payload:
        siblings.length > 0
          ? createSiblingPayload(siblings, "json")
          : fallbackPayload(),
      replies: [],
    };
    form.insert(ICD.formPath.messages, message, held.at(-1)?.key);
    made.current.add(message.key);
    ctx.set(path.messages, [
      ...source.messages,
      { message: message.key, bindings: [], disabledBindings: [] },
    ]);
    const shown = [...source.messages.map((m) => m.message), message.key];
    onExpand((prev) =>
      unique.unique([
        ...prev,
        sourceKey,
        ...shown.map((m) => messageKey(sourceKey, m)),
      ]),
    );
    onSelect([messageKey(sourceKey, message.key)]);
    treeRef.current?.focus();
  };

  const setMessage = (sourceKey: string, icdKey: icd.Key, message: icd.Message) => {
    const path = pathOf(sourceKey);
    const source = ctx.get(path).value;
    const [prior] = source.messages;
    if (source.icd === icdKey && prior.message === message.key) return;
    const was = heldMessage(formats, source.icd, prior.message);
    // Each field that reads takes the binding of the field that was at its pointer.
    const disabledBindings =
      was == null
        ? []
        : moveBindings([...prior.bindings, ...prior.disabledBindings], was, message);
    const fields = message.payload.fields;
    const readable = fields.filter(isReadable);
    const timestamps = fields.filter((f) => "type" in f && f.type === "timestamp");
    const time =
      timestamps.length === 1 && givesTime(timestamps[0]) ? timestamps[0] : undefined;
    removeMade({
      formats,
      made: made.current,
      icd: source.icd,
      message: prior.message,
      usedElsewhere: all().some(
        (s) =>
          s.key !== sourceKey &&
          sourceOf(s)?.messages.some((m) => m.message === prior.message),
      ),
    });
    ctx.batch(() => {
      ctx.set(path.icd, icdKey);
      ctx.set(path.messages, [
        readable.reduce<icd.ReadMessage>((m, { key }) => withRead(m, key, true), {
          message: message.key,
          bindings: [],
          disabledBindings,
        }),
      ]);
      if (time != null)
        ctx.set(path.messages[0], withTime(ctx.get(path.messages[0]).value, time.key));
    });
  };

  const setNewMessage = (sourceKey: string, format: payload.Format) => {
    const { icd: icdKey } = ctx.get(pathOf(sourceKey)).value;
    const form = formatOf(formats, icdKey);
    const held = form.value().messages;
    const message: icd.Message = {
      key: uuid.create(),
      name: messageName(sourceKey, held),
      payload: createPayload(format),
      replies: [],
    };
    form.insert(ICD.formPath.messages, message, held.at(-1)?.key);
    made.current.add(message.key);
    setMessage(sourceKey, icdKey, message);
  };

  /** @returns the message of a read of a source, when the ICD holds it. */
  const heldRead = (sourceKey: string, r: number): icd.Message | undefined => {
    const { icd: icdKey, messages } = ctx.get(pathOf(sourceKey)).value;
    return heldMessage(formats, icdKey, messages[r].message);
  };

  /** Whether the ICD holds the message of a read of a source. */
  const takesFields = (sourceKey: string, r: number): boolean =>
    heldRead(sourceKey, r) != null;

  const addField = (sourceKey: string, r: number) => {
    const source = ctx.get(pathOf(sourceKey)).value;
    const held = heldRead(sourceKey, r);
    if (held == null) return;
    const message = held.key;
    const field = createMessageField(held.payload);
    ctx.batch(() => {
      formatOf(formats, source.icd).insert(
        fieldsPath(message),
        field,
        held.payload.fields.at(-1)?.key,
      );
      read(sourceKey, r, treeFieldOf(field), true);
    });
    const parent = source.messages.length > 1 ? [messageKey(sourceKey, message)] : [];
    onExpand((prev) => unique.unique([...prev, sourceKey, ...parent]));
    onSelect([fieldKey(sourceKey, message, field.key)]);
    treeRef.current?.focus();
  };

  /**
   * Removes each chosen field from its message in the ICD and from each read of it. A
   * read whose time field is the field takes its time on arrival.
   */
  const removeFields = (chosen: FieldNode[]) => {
    ctx.batch(() => {
      for (const { source, read: r, field } of chosen) {
        const { icd: icdKey, messages } = ctx.get(pathOf(source)).value;
        const { message } = messages[r];
        formatOf(formats, icdKey).remove(fieldsPath(message)[field.key]);
        for (const s of all())
          sourceOf(s)?.messages.forEach((m, i) => {
            if (m.message === message)
              ctx.set(pathOf(s.key).messages[i], withoutField(m, field.key));
          });
      }
    });
    onSelect([]);
  };

  /** @returns a copy of binding on a new channel in the folder of its channel. */
  const copyBinding = (binding: icd.ReadBinding): icd.ReadBinding =>
    inheritFolder({ ...Task.unbindRead(binding), name: "" }, binding);

  /**
   * Copies each chosen field after it in its message. Each chosen source that reads the
   * field reads its copy into a new channel in the folder of the field's channel.
   * Selects the first copy.
   */
  const duplicateFields = (chosen: FieldNode[]) => {
    const copies = new Map<string, Field>();
    const keys: string[] = [];
    ctx.batch(() => {
      for (const { source, read: r, field } of chosen) {
        const path = pathOf(source);
        const { icd: icdKey, messages } = ctx.get(path).value;
        const { message } = messages[r];
        const at = `${message}/${field.key}`;
        let copy = copies.get(at);
        if (copy == null) {
          const taken = fieldsOf(formats, icdKey, message).map(({ name }) => name);
          copy = {
            ...fullField(source, r, field.key),
            key: uuid.create(),
            name: copyName(field.name, taken),
          };
          formatOf(formats, icdKey).insert(fieldsPath(message), copy, field.key);
          copies.set(at, copy);
        }
        const bindings = path.messages[r].bindings;
        const value = ctx.get(bindings).value;
        const binding = value.find(({ field: key }) => key === field.key);
        if (binding != null)
          ctx.set(bindings, [...value, { ...copyBinding(binding), field: copy.key }]);
        keys.push(fieldKey(source, message, copy.key));
      }
    });
    onSelect(keys.slice(0, 1));
  };

  /**
   * Copies each chosen source after it. A copy reads the messages of its source, each
   * field into a new channel in the folder of the field's channel. Selects the first
   * copy.
   */
  const duplicateSources = (chosen: SourceNode[]) => {
    const copies: InitialSource[] = [];
    ctx.batch(() => {
      for (const { source } of chosen) {
        const list = listOf(source);
        const key = id.create();
        ctx.insert(
          list,
          { ...ctx.get(deep.widen<S[]>(list)[source]).value, key },
          source,
        );
        const messages = ctx
          .get(pathOf(source).messages)
          .value.map((message): icd.ReadMessage => ({
            ...message,
            bindings: message.bindings.map(copyBinding),
            disabledBindings: message.disabledBindings.map(copyBinding),
          }));
        ctx.set(pathOf(key).messages, messages);
        copies.push({ key, messages });
      }
    });
    onExpand((prev) => unique.unique([...prev, ...initialExpanded(copies)]));
    onSelect([copies[0].key]);
  };

  const handleSelect: UseReturn["handleSelect"] = (keys, { clicked }) => {
    onSelect(keys);
    const kind = clicked == null ? undefined : byKey.get(clicked)?.kind;
    if (clicked != null && kind !== "field") tree.expand(clicked);
  };

  /** Sets whether the task reads each chosen field, and enables each chosen source. */
  const setEnabled = (chosen: (SourceNode | FieldNode)[], enabled: boolean) =>
    ctx.batch(() => {
      for (const node of chosen)
        if (node.kind === "source") ctx.set(disabledPath(node.source), !enabled);
        else read(node.source, node.read, node.field, enabled);
    });
  const isEnabled = (node: SourceNode | FieldNode): boolean => {
    if (node.kind === "source") return !ctx.get(disabledPath(node.source)).value;
    return ctx
      .get(pathOf(node.source).messages[node.read].bindings)
      .value.some(({ field }) => field === node.field.key);
  };
  /** Removes each chosen source, and each chosen message from its source. */
  const removeNodes = (chosen: (SourceNode | MessageNode)[]) => {
    const removed = new Set(
      chosen.flatMap((n) => (n.kind === "source" ? [n.source] : [])),
    );
    const dropped = new Map<string, Set<number>>();
    for (const n of chosen)
      if (n.kind === "message" && !removed.has(n.source))
        dropped.set(n.source, (dropped.get(n.source) ?? new Set()).add(n.read));
    ctx.batch(() => {
      dropped.forEach((reads, source) => {
        const path = pathOf(source).messages;
        ctx.set(
          path,
          ctx.get(path).value.filter((_, r) => !reads.has(r)),
        );
      });
      if (removed.size > 0)
        lists().forEach(([, list]) =>
          Form.fieldListUtils(ctx, list).remove([...removed]),
        );
    });
    onSelect([]);
  };
  /** Removes each chosen group with its sources. */
  const removeGroups = (chosen: string[]) => {
    if (grouping == null) throw new Error("The task tree has no groups to remove");
    Form.fieldListUtils(ctx, grouping.path).remove(chosen);
    onSelect([]);
  };
  /**
   * @returns whether the chosen nodes can go: sources, and messages that leave each of
   * their sources at least one.
   */
  const isRemovable = (chosen: Node[]): chosen is (SourceNode | MessageNode)[] => {
    if (chosen.some(({ kind }) => kind === "field")) return false;
    const counts = new Map<string, number>();
    for (const n of chosen) if (n.kind === "message") map.increment(counts, n.source);
    return [...counts].every(
      ([source, count]) =>
        chosen.some((n) => n.kind === "source" && n.source === source) ||
        count < ctx.get(pathOf(source).messages).value.length,
    );
  };
  /** @returns whether the source of a key reads ICD messages. */
  const readsMessages = (key: string): boolean =>
    all().some((s) => s.key === key && sourceOf(s) != null);
  /** @returns the moves of the channels of a read, or of one field of it. */
  const readMoves = (source: string, r: number, field?: icd.FieldKey): Move[] => {
    const { bindings, disabledBindings } = pathOf(source).messages[r];
    return [bindings, disabledBindings].map((path) => moveOf(ctx, path, field));
  };
  const movesOf = (node: Node): Move[] => {
    if (node.kind === "field") return readMoves(node.source, node.read, node.field.key);
    if (node.kind === "message") return readMoves(node.source, node.read);
    if (!readsMessages(node.source))
      return sourceMove == null ? [] : [sourceMove(node.source)];
    const { value } = ctx.get(pathOf(node.source).messages);
    return value.flatMap((_, r) => readMoves(node.source, r));
  };
  const contextMenu = ({ keys }: Menu.ContextMenuMenuProps) => {
    const chosenGroups = keys.filter((k) => groups.has(k));
    const chosen = keys.flatMap((k) => byKey.get(k) ?? []);
    const grouped =
      grouping == null
        ? []
        : chosenGroups.flatMap((k) =>
            ctx
              .get(grouping.sourcesOf(k))
              .value.map(({ key }): SourceNode => ({ kind: "source", source: key })),
          );
    const moveItem = <MoveToFolder moves={[...chosen, ...grouped].flatMap(movesOf)} />;
    if (chosenGroups.length > 0)
      return (
        <Task.Views.ContextMenu
          keys={keys}
          extraMenuItems={moveItem}
          onRemove={
            chosenGroups.length === keys.length
              ? () => removeGroups(chosenGroups)
              : undefined
          }
        />
      );
    const switchable = chosen.filter(
      (n): n is SourceNode | FieldNode => n.kind !== "message",
    );
    const off = switchable.filter((n) => !isEnabled(n));
    const [only] = chosen;
    const source =
      chosen.length === 1 && only.kind === "source" && readsMessages(only.source)
        ? only.source
        : undefined;
    let onAddField: (() => void) | undefined;
    if (
      chosen.length === 1 &&
      only.kind === "message" &&
      takesFields(only.source, only.read)
    )
      onAddField = () => addField(only.source, only.read);
    else if (
      source != null &&
      ctx.get(pathOf(source).messages).value.length === 1 &&
      takesFields(source, 0)
    )
      onAddField = () => addField(source, 0);
    const fields = chosen.filter((n): n is FieldNode => n.kind === "field");
    const sources = chosen.filter((n): n is SourceNode => n.kind === "source");
    let onDuplicate: (() => void) | undefined;
    if (fields.length > 0 && fields.length === chosen.length)
      onDuplicate = () => duplicateFields(fields);
    else if (
      sources.length > 0 &&
      sources.length === chosen.length &&
      sources.every(({ source }) => readsMessages(source))
    )
      onDuplicate = () => duplicateSources(sources);
    let onRemove: (() => void) | undefined;
    let deleteMenuItem: ReactNode;
    if (fields.length > 0 && fields.length === chosen.length) {
      const deleted = fields.map(({ source, read: r, field }) => {
        const { icd: icdKey, messages } = ctx.get(pathOf(source)).value;
        return { icd: icdKey, message: messages[r].message, field };
      });
      deleteMenuItem = deleteItem(deleted, () => removeFields(fields));
    } else if (isRemovable(chosen)) onRemove = () => removeNodes(chosen);
    const tareChannels = fields.flatMap(({ source, read, field }) => {
      if (ctx.get(disabledPath(source)).value) return [];
      const binding = ctx
        .get(pathOf(source).messages[read].bindings)
        .value.find(({ field: key }) => key === field.key);
      return binding == null ? [] : [binding.channel];
    });
    return (
      <Task.Views.ContextMenu
        keys={keys}
        onRemove={onRemove}
        deleteMenuItem={deleteMenuItem}
        onEnable={off.length > 0 ? () => setEnabled(switchable, true) : undefined}
        onDisable={
          switchable.some(isEnabled) ? () => setEnabled(switchable, false) : undefined
        }
        onAddField={onAddField}
        onDuplicate={onDuplicate}
        tareChannels={tareable ? tareChannels : undefined}
        extraMenuItems={
          <>
            {source != null && (
              <Menu.Item itemKey="addMessage" onClick={() => addMessage(source)}>
                <Icon.Add />
                Add message
              </Menu.Item>
            )}
            {moveItem}
          </>
        }
      />
    );
  };

  const renderItem = ({ key, ...p }: Tree.ItemRenderProps<string>) => {
    if (grouping != null && groups.has(p.itemKey))
      return <grouping.Item key={key} {...p} />;
    const node = byKey.get(p.itemKey);
    if (node?.kind === "field")
      return (
        <FieldItem
          key={key}
          {...p}
          path={pathOf(node.source)}
          node={node}
          onChange={(on) => read(node.source, node.read, node.field, on)}
          tareable={tareable}
        />
      );
    if (node?.kind === "message")
      return (
        <MessageItem key={key} {...p} path={pathOf(node.source)} read={node.read} />
      );
    return <SourceItem key={key} {...p} />;
  };

  const currentGroup = first != null && groups.has(first) ? first : undefined;
  return {
    tree: { ...tree, problems },
    handleSelect,
    contextMenu,
    renderItem,
    current,
    currentGroup,
    addField,
    readFields,
    addMessage,
    setMessage,
    setNewMessage,
  };
};
