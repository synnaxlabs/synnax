// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Select } from "@synnaxlabs/lyra/select";
import { deep, record } from "@synnaxlabs/x";
import type { ReactElement } from "react";
import type { z } from "zod";

import { Device } from "@/feature/modbus/device";
import type { Channel, ReadChannelType } from "@/feature/modbus/task/types";
import { CSS } from "@/platform/css";
import type { Task } from "@/platform/task";

/** The name and description of each register type. */
export const REGISTERS: Record<ReadChannelType, { name: string; description: string }> =
  {
    coil: { name: "Coil", description: "Bit, read and write" },
    discrete_input: { name: "Discrete input", description: "Bit, read only" },
    input_register: { name: "Input register", description: "Word, read only" },
    holding_register: { name: "Holding register", description: "Word, read and write" },
    input_register_string: {
      name: "Input register string",
      description: "Characters, read only",
    },
    holding_register_string: {
      name: "Holding register string",
      description: "Characters, read and write",
    },
    input_register_bit: {
      name: "Input register bit",
      description: "Bit of a word, read only",
    },
    holding_register_bit: {
      name: "Holding register bit",
      description: "Bit of a word, read and write",
    },
  };

export const REGISTER_TYPES = record.keys(REGISTERS);

/** Names the fields of a channel's cells by its register, such as "Coil 5". */
export const REGISTER_ERRORS: Task.RowErrors<Channel> = {
  rowName: ({ type, address }) => `${REGISTERS[type].name} ${address}`,
  fields: {
    type: "type",
    address: "",
    bit: "bit",
    length: "length",
    dataType: "data type",
  },
};

// A bit is one cell and a word two, and a bit of a word is one cell. The outline cut
// from the inside marks read only.
const SHAPES: Record<"bit" | "word", [outer: string, inner: string]> = {
  bit: ["M7.5 6h9v12h-9z", "M9.5 8v8h5V8z"],
  word: ["M2 6h9v12H2zM13 6h9v12h-9z", "M4 8v8h5V8zM15 8v8h5V8z"],
};

const WORD_TYPES = new Set<ReadChannelType>([
  "input_register",
  "holding_register",
  "input_register_string",
  "holding_register_string",
]);

const READ_ONLY_TYPES = new Set<ReadChannelType>([
  "discrete_input",
  "input_register",
  "input_register_string",
  "input_register_bit",
]);

export interface RegisterGlyphProps {
  type: ReadChannelType;
}

/** A register type as its width in cells, solid when it can be written. */
export const RegisterGlyph = ({ type }: RegisterGlyphProps): ReactElement => {
  const [outer, inner] = SHAPES[WORD_TYPES.has(type) ? "word" : "bit"];
  const readOnly = READ_ONLY_TYPES.has(type);
  return (
    <svg
      viewBox="0 0 24 24"
      className={CSS.BE("modbus", "glyph")}
      fill="currentColor"
      aria-hidden
    >
      <path fillRule="evenodd" d={readOnly ? `${outer}${inner}` : outer} />
    </svg>
  );
};

/** The schema of each register type that a task's channels can take. */
export type ChannelSchemas<C extends Channel> = Record<C["type"], z.ZodType<C>>;

export interface RegisterFieldProps<C extends Channel> {
  /** The channel's form path. */
  path: deep.Target<C>;
  schemas: ChannelSchemas<C>;
}

/**
 * Selects a channel's register type. A new type keeps the fields that the type also
 * has, and resets the rest.
 */
export const RegisterField = <C extends Channel>({
  path,
  schemas,
}: RegisterFieldProps<C>): ReactElement | null => {
  const field = Form.useField(deep.widen<{ type: C["type"] }>(path).type, {
    onChange: (value, { get, set }) => {
      const prev = get(path).value;
      if (prev.type === value) return;
      const schema: z.ZodType<C> = schemas[value];
      const next = schema.parse({ type: value });
      set(path, { ...deep.overrideValidItems(next, prev, schema), type: value });
    },
  });
  if (field == null) return null;
  return (
    <Select.Simple<C["type"]>
      value={field.value}
      onChange={field.onChange}
      preview={field.preview}
      allowNone={false}
      resourceName="register type"
      triggerProps={Device.SHADOW_TRIGGER_PROPS}
      dialogProps={Device.MENU_PROPS}
    >
      {REGISTER_TYPES.filter((t): t is C["type"] => t in schemas).map((t) => (
        <Select.Item<C["type"]>
          key={t}
          itemKey={t}
          aria-label={REGISTERS[t].name}
          aria-description={REGISTERS[t].description}
        >
          <Device.Option glyph={<RegisterGlyph type={t} />} {...REGISTERS[t]} />
        </Select.Item>
      ))}
    </Select.Simple>
  );
};
