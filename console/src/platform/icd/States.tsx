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
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Enumeration as PEnumeration, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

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

interface EntriesProps {
  enumeration: enumeration.Key;
}

/** Shows each entry of the enumeration on a line: its color, name, and value. */
const Entries = ({ enumeration: key }: EntriesProps): ReactElement | null => {
  const { data } = PEnumeration.useResult({ key });
  if (data == null || data.entries.length === 0) return null;
  return (
    <div className={CSS.BE("icd-states", "entries")} role="list" aria-label="Entries">
      {data.entries.map((e) => (
        <div key={e.key} className={CSS.BE("icd-states", "entry")} role="listitem">
          <span className={CSS.BE("icd-states", "color")}>
            <PEnumeration.Colors entries={[e]} />
          </span>
          <Text.Text overflow="fade">{e.name}</Text.Text>
          <Text.Text variant="numeric" color={9}>
            {e.value}
          </Text.Text>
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
  const handleChange = (next?: enumeration.Key): void => {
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
      {linked != null && <Entries enumeration={linked} />}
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
