// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/States.css";

import { DisconnectedError, type enumeration, type icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Enumeration as PEnumeration, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import { Fragment, type ReactElement, type Ref, useRef, useState } from "react";

import { CSS } from "@/platform/css";
import { Enumeration } from "@/platform/enumeration";
import { EnumValues } from "@/platform/icd/EnumValues";
import { remapWords } from "@/platform/icd/words";

/** A JSON field that can link an enumeration. */
type Linkable =
  | icd.FloatJSONField
  | icd.IntegerJSONField
  | icd.UnsignedJSONField
  | icd.BooleanJSONField;

const LINKABLE: Record<Linkable["type"], true> = {
  float: true,
  integer: true,
  unsigned: true,
  boolean: true,
};

/** @returns whether the field can link an enumeration. */
export const isLinkable = (field: icd.JSONField): field is Linkable =>
  field.type in LINKABLE;

/** A JSON field whose device uses words for the entries of its enumeration. */
export type Worded = Linkable & { states: icd.States };

/** @returns whether the field links an enumeration and has at least one word. */
export const hasWords = (field: icd.JSONField): field is Worded =>
  isLinkable(field) && field.states != null && field.states.words.length > 0;

/** The raw value of a field of each type that holds an entry value. */
const RAW_VALUES: Record<
  Linkable["type"],
  (value: number) => number | string | boolean
> = { float: (v) => v, integer: String, unsigned: String, boolean: (v) => v !== 0 };

export interface WordValueProps {
  /** The form path of the value, such as the default of the field. */
  path: deep.Target<number | string | boolean | undefined>;
  field: Worded;
  label: string;
}

/**
 * Picks a value of a field with words. Each option is the first word of an entry, and a
 * pick stores the value of that entry. A word that spells a number picks its own entry.
 */
export const WordValue = ({ path, field, label }: WordValueProps): ReactElement => {
  const { set, mode } = Form.useContext();
  const state = Form.useFieldState(path, { optional: true });
  const { enumeration: key, words } = field.states;
  const { data } = PEnumeration.useResult({ key });
  const options = (data?.entries ?? []).flatMap((e) => {
    const word = words.find((w) => w.entry === e.key);
    return word == null ? [] : [{ entry: e, word: word.text }];
  });
  const raw = state?.value == null ? undefined : Number(state.value);
  return (
    <Input.Item
      label={label}
      padHelpText={false}
      status={state?.status.variant}
      helpText={state?.status.message}
    >
      <Select.Simple<number>
        resourceName="word"
        value={options.some(({ entry }) => entry.value === raw) ? raw : undefined}
        onChange={(value: number) => set(path, RAW_VALUES[field.type](value))}
        allowNone={false}
        searchHidden
        preview={mode === "preview"}
        triggerProps={{ "aria-label": label }}
      >
        {options.map(({ entry, word }) => (
          <Select.Item key={entry.value} itemKey={entry.value}>
            <PEnumeration.Colors entries={[entry]} />
            {word}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

interface WordProps {
  path: deep.Target<string | undefined>;
  label: string;
  onChange: (text: string) => void;
  autoFocus: boolean;
  ref: Ref<HTMLInputElement>;
}

/** Edits the text of one word. The Core's problems with it show on hover. */
const Word = ({ path, label, onChange, autoFocus, ref }: WordProps): ReactElement => {
  const { mode } = Form.useContext();
  const state = Form.useFieldState(path, { optional: true });
  return (
    <Input.Item
      showLabel={false}
      showHelpText={false}
      status={state?.status.variant}
      helpText={state?.status.message}
    >
      <Input.Text
        value={state?.value ?? ""}
        onChange={onChange}
        placeholder="None"
        aria-label={label}
        autoFocus={autoFocus}
        preview={mode === "preview"}
        ref={ref}
      />
    </Input.Item>
  );
};

interface WordsProps {
  path: deep.Path<icd.States>;
  words: icd.Word[];
  entry: enumeration.Entry;
}

/**
 * Edits the words of one entry, one input each. An entry with no word shows one empty
 * input: typing in it adds a word, and clearing an entry's only word removes it.
 */
const Words = ({ path, words, entry }: WordsProps): ReactElement => {
  const { set, mode } = Form.useContext();
  const [added, setAdded] = useState<number>();
  const inputs = useRef<(HTMLInputElement | null)[]>([]);
  const own = words.flatMap((w, i) => (w.entry === entry.key ? [i] : []));
  const editable = mode !== "preview";
  const setWords = (next: icd.Word[]): void => set(path.words, next);
  const without = (i: number): icd.Word[] => words.filter((_, j) => j !== i);
  const handleChange = (i: number, text: string): void => {
    if (i === words.length) return setWords([...words, { text, entry: entry.key }]);
    if (text === "" && own.length === 1) return setWords(without(i));
    set(path.words[i].text, text);
  };
  const handleAdd = (): void => {
    setAdded(words.length);
    setWords([...words, { text: "", entry: entry.key }]);
  };
  const handleRemove = (n: number): void => {
    setWords(without(own[n]));
    // The next word moves into the input of a removed word. The last word has none.
    inputs.current[Math.min(n, own.length - 2)]?.focus();
  };
  // The empty input of an entry with no word stands for the word a typed text adds.
  const slots = own.length === 0 ? [words.length] : own;
  const label = `${entry.name} word`;
  return (
    <div className={CSS.BE("icd-states", "words")}>
      {slots.map((i, n) => (
        <Fragment key={n}>
          <Word
            path={path.words[i].text}
            label={label}
            onChange={(text) => handleChange(i, text)}
            autoFocus={i === added}
            ref={(input) => {
              inputs.current[n] = input;
            }}
          />
          <span>
            {editable && own.length > 0 && n === slots.length - 1 && (
              <Button.Button
                variant="text"
                size="small"
                tooltip={`Add ${entry.name} word`}
                onClick={handleAdd}
              >
                <Icon.Add />
              </Button.Button>
            )}
          </span>
          <span>
            {editable && own.length > 1 && (
              <Button.Button
                variant="text"
                size="small"
                tooltip={`Remove ${entry.name} word`}
                onClick={() => handleRemove(n)}
              >
                <Icon.Close />
              </Button.Button>
            )}
          </span>
        </Fragment>
      ))}
    </div>
  );
};

interface EntriesProps {
  path: deep.Path<icd.States>;
  states: icd.States;
}

/**
 * Shows each entry of the enumeration on a line: its color, name, value, and the words
 * that stand for it on the device.
 */
const Entries = ({ path, states }: EntriesProps): ReactElement | null => {
  const { data } = PEnumeration.useResult({ key: states.enumeration });
  if (data == null || data.entries.length === 0) return null;
  return (
    <div className={CSS.BE("icd-states", "entries")} role="list" aria-label="Entries">
      {data.entries.map((e) => (
        <div key={e.key} className={CSS.BE("icd-states", "entry")} role="listitem">
          <span>
            <PEnumeration.Colors entries={[e]} />
          </span>
          <Text.Text overflow="fade">{e.name}</Text.Text>
          <Text.Text variant="numeric" color={9}>
            {e.value}
          </Text.Text>
          <Words path={path} words={states.words} entry={e} />
        </div>
      ))}
    </div>
  );
};

interface StatesProps {
  path: deep.Path<icd.JSONField>;
  field: Linkable;
}

/**
 * Picks the enumeration that a field holds, and shows its entries. A change of
 * enumeration moves each word to the entry with its value, and drops the word when no
 * entry has it.
 */
const States = ({ path, field }: StatesProps): ReactElement => {
  const { set, remove, mode } = Form.useContext();
  const client = PSynnax.use();
  const handleError = Status.useErrorHandler();
  const statesPath = deep.variant(path, "type", field.type).states;
  const linked = field.states?.enumeration;
  const latest = useRef(0);
  const handleChange = (next?: enumeration.Key): void => {
    const change = ++latest.current;
    if (next == null) return remove(statesPath);
    const words = field.states?.words ?? [];
    if (linked == null || words.length === 0)
      return set(statesPath, { enumeration: next, words });
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const [from, to] = await Promise.all([
        client.enumerations.retrieve(linked),
        client.enumerations.retrieve(next),
      ]);
      // A later change replaced this one while the enumerations loaded.
      if (change !== latest.current) return;
      set(statesPath, {
        enumeration: next,
        words: remapWords(words, from.entries, to.entries),
      });
    }, "Failed to change the enumeration");
  };
  return (
    <Input.Item label="Enumeration" padHelpText={false}>
      <Enumeration.CreatePromptProvider>
        <PEnumeration.Picker
          value={linked}
          onChange={handleChange}
          draft={() => ({ name: field.name, entries: PEnumeration.createEntries() })}
          preview={mode === "preview"}
        />
      </Enumeration.CreatePromptProvider>
      {field.states != null && (
        <Entries path={deep.present(statesPath)} states={field.states} />
      )}
    </Input.Item>
  );
};

export interface MappingProps {
  /** The form path of the field. */
  path: deep.Path<icd.JSONField>;
}

/**
 * Edits how a JSON field maps document values to channel values. A string field, or a
 * field that holds an enum mapping, edits the mapping. Any other number or boolean
 * field picks an enumeration. Renders nothing for another type.
 */
export const Mapping = ({ path }: MappingProps): ReactElement | null => {
  const field = Form.useFieldValue(path);
  if (field.type === "string" || (isLinkable(field) && field.enumValues.length > 0))
    return <EnumValues path={path} label="Enum mapping" />;
  if (!isLinkable(field)) return null;
  return <States path={path} field={field} />;
};
