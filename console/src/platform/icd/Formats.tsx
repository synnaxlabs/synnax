// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd, type Synnax } from "@synnaxlabs/client";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Access, ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { unique } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  useContext,
  useEffect,
  useLayoutEffect,
  useState,
} from "react";

import { fieldNames } from "@/platform/icd/fieldNames";
import { fieldsPath, jsonFields, type Messages, mostRead } from "@/platform/icd/read";
import { Task } from "@/platform/task";

/** The form that edits an ICD. */
export type FormatForm = ReturnType<typeof PICD.useForm>["form"];

/** The open forms of the ICDs that a read task reads, by ICD key. */
export type Formats = ReadonlyMap<icd.Key, FormatForm>;

const Context = createContext<Formats>(new Map());
Context.displayName = "ICD.FormatsContext";

/** @returns the forms that an enclosing WithFormats opens. */
export const useFormats = (): Formats => useContext(Context);

/**
 * @returns the open form of an ICD that the task reads.
 * @throws {Error} if the form is not open, as in the render before a new ICD's form
 * opens. Read a form in render with formats.get.
 */
export const formatOf = (formats: Formats, key: icd.Key): FormatForm => {
  const format = formats.get(key);
  if (format == null) throw new Error(`The form of ICD ${key} is not open`);
  return format;
};

/** @returns the messages of each open ICD, by ICD key. */
export const messagesOf = (formats: Formats): Messages =>
  new Map([...formats].map(([key, form]) => [key, form.value().messages]));

/** @returns what read takes from formats, current with each edit of a form. */
const useCurrent = <T,>(formats: Formats, read: (formats: Formats) => T): T => {
  const [value, setValue] = useState(() => read(formats));
  useEffect(() => {
    const update = () => setValue(read(formats));
    update();
    const destructors = [...formats.values()].map((form) => form.bind(update));
    return () => destructors.forEach((destroy) => destroy());
  }, [formats, read]);
  return value;
};

/** @returns the messages of each open ICD, by ICD key, current with each edit. */
export const useMessages = (): Messages => useCurrent(useFormats(), messagesOf);

const valuesOf = (formats: Formats): Pick<icd.ICD, "key" | "name" | "messages">[] =>
  [...formats].map(([key, form]) => ({ key, ...form.value() }));

/** @returns each ICD that formats open, current with each edit. */
export const useValues = (
  formats: Formats,
): Pick<icd.ICD, "key" | "name" | "messages">[] => useCurrent(formats, valuesOf);

/**
 * @returns a message of an ICD that an enclosing WithFormats opens, current with each
 * edit, or null when the ICD has no message with the key or its form is not open yet.
 */
export const useMessage = (
  icdKey: icd.Key,
  message: icd.MessageKey,
): icd.Message | null =>
  PForm.useFieldValue(PICD.formPath.messages[message], {
    optional: true,
    ctx: useFormats().get(icdKey),
  });

export interface EditParams {
  client: Synnax | null;
  /** The open forms of the ICDs that the targets send messages of. */
  formats: Formats;
  icd: icd.Key;
}

/** @returns whether the user can edit the ICD, through its open form or on the Core. */
export const editable = ({ client, formats, icd: key }: EditParams): boolean => {
  const form = formats.get(key);
  if (form != null) return form.mode === "normal";
  return Access.updateGranted({ client, id: icd.resourceID(key) });
};

/** An edit that an add makes to an ICD. */
export interface Edit {
  icd: icd.Key;
  /** The message that gains fields. Absent, the edit adds a message. */
  appendsTo?: icd.MessageKey;
}

export interface AddDisabledReasonParams extends Omit<EditParams, "icd"> {
  edits: Edit[];
  /** The ICDs of edits that no form opens. */
  holders?: icd.ICD[];
}

/**
 * @returns why an add cannot make edits: the first edit to an ICD that the user cannot
 * edit. Undefined when the user can edit every ICD of edits.
 */
export const addDisabledReason = ({
  client,
  formats,
  edits,
  holders = [],
}: AddDisabledReasonParams): string | undefined => {
  const edit = edits.find(({ icd: key }) => !editable({ client, formats, icd: key }));
  if (edit == null) return undefined;
  const held =
    formats.get(edit.icd)?.value() ?? holders.find(({ key }) => key === edit.icd);
  if (held == null) throw new Error(`No ICD has the key ${edit.icd}`);
  if (edit.appendsTo == null)
    return `New messages go to ${held.name}, which you cannot edit`;
  const message = held.messages.find(({ key }) => key === edit.appendsTo);
  if (message == null)
    throw new Error(`${held.name} has no message with the key ${edit.appendsTo}`);
  return `Adds to ${message.name} of ${held.name}, which you cannot edit`;
};

/**
 * @returns why an add cannot make a message in the ICD of the most entries, as
 * addDisabledReason says. Undefined when no entry has an ICD, so the add makes a new
 * one, and while the form of that ICD is not open yet.
 */
export const useAddDisabledReason = (
  entries: { icd: icd.Key }[],
): string | undefined => {
  const client = PSynnax.use();
  const formats = useFormats();
  const home = mostRead(entries);
  if (home == null || !formats.has(home)) return undefined;
  return addDisabledReason({ client, formats, edits: [{ icd: home }] });
};

/** @returns a message of an open ICD, or undefined when the ICD has none. */
export const heldMessage = (
  formats: Formats,
  icdKey: icd.Key,
  message: icd.MessageKey,
): icd.Message | undefined =>
  formats
    .get(icdKey)
    ?.value()
    .messages.find(({ key }) => key === message);

/**
 * Removes each of keys from the replies of the messages of an ICD, through its form, so
 * that no message names a reply that a removal of the messages of keys takes out.
 */
export const removeReplies = (
  form: Pick<FormatForm, "get" | "set">,
  keys: icd.MessageKey[],
): void => {
  const removed = new Set(keys);
  for (const { key, replies } of form.get<icd.Message[]>(PICD.formPath.messages).value)
    if (replies.some((reply) => removed.has(reply)))
      form.set(
        PICD.formPath.messages[key].replies,
        replies.filter((reply) => !removed.has(reply)),
      );
};

/** Inserts entries into the lists of one ICD. */
export type Inserter = Pick<FormatForm, "insert">;

/** @returns an inserter that adds each insert to actions, for a dispatch to an ICD. */
export const actionInserter = (actions: icd.Action[]): Inserter => ({
  insert: (path, value, after) =>
    actions.push(icd.insert({ path: String(path).split("."), value, after })),
});

/**
 * Appends each field whose pointer the message lacks.
 * @returns the fields it appends.
 */
export const appendFields = (
  to: Inserter,
  message: icd.Message,
  fields: icd.JSONField[],
): icd.JSONField[] => {
  const held = jsonFields(message);
  const pointers = new Set(held.map(({ pointer }) => pointer));
  const added = fields.filter(({ pointer }) => !pointers.has(pointer));
  const names = fieldNames(
    added.map(({ pointer }) => pointer),
    held.map(({ name }) => name),
  );
  const appended = added.map((field, i) => ({ ...field, name: names[i] }));
  let after = held.at(-1)?.key;
  for (const field of appended) {
    to.insert(fieldsPath(message.key), field, after);
    after = field.key;
  }
  return appended;
};

/**
 * @returns the key that a read binds in place of key once appendFields appends planned
 * to a message, or undefined for none. A planned field that it skips is not bound, but
 * the time field binds the held field of its pointer, as a read binds its time field.
 * @param fields - The fields of the message after the append.
 */
export const boundKey = (
  fields: icd.JSONField[],
  planned: icd.JSONField[],
  time: icd.FieldKey | undefined,
  key: icd.FieldKey,
): icd.FieldKey | undefined => {
  const field = planned.find((f) => f.key === key);
  if (field == null || fields.some((f) => f.key === key)) return key;
  if (key !== time) return undefined;
  return fields.find((f) => f.pointer === field.pointer)?.key;
};

interface OpenFormatProps {
  icdKey: icd.Key;
  /** Takes the form of the ICD once it opens, and null once it closes. */
  onChange: (icdKey: icd.Key, form: FormatForm | null) => void;
}

const OpenFormat = ({ icdKey, onChange }: OpenFormatProps): null => {
  const isPreview = Task.useIsPreview();
  const canEdit = Access.useUpdateGranted(icd.resourceID(icdKey));
  const { form, flush, settled } = PICD.useForm({
    query: { key: icdKey },
    mode: isPreview || !canEdit ? "preview" : "normal",
  });
  PICD.useCheck({ key: icdKey, form });
  // An ICD edit changes the config hash of each task that uses it, and a deploy pins
  // its start to the hash that the cache holds.
  Task.useFlushFirst(async () => {
    if (!(await flush())) return false;
    await settled();
    return true;
  });
  useLayoutEffect(() => {
    onChange(icdKey, form);
    return () => onChange(icdKey, null);
  }, [icdKey, form, onChange]);
  return null;
};

export interface WithFormatsProps extends PropsWithChildren {
  /** The ICDs to open. A key may repeat. */
  icdKeys: icd.Key[];
}

/**
 * Opens the form of each ICD in icdKeys, for useFormats in children. Each edit updates
 * the ICD at once, and deploying the task flushes pending edits first. The forms open
 * beside children, so a new ICD does not mount children again, but children can render
 * once before its form opens.
 */
export const WithFormats = ({ icdKeys, children }: WithFormatsProps): ReactElement => {
  const [formats, setFormats] = useState<Formats>(() => new Map());
  const handleChange = (key: icd.Key, form: FormatForm | null) =>
    setFormats((prev) => {
      const next = new Map(prev);
      if (form == null) next.delete(key);
      else next.set(key, form);
      return next;
    });
  return (
    <>
      {unique.unique(icdKeys).map((key) => (
        <OpenFormat key={key} icdKey={key} onChange={handleChange} />
      ))}
      <Context value={formats}>{children}</Context>
    </>
  );
};
