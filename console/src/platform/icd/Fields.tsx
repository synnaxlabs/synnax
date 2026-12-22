// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/Fields.css";

import type { icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep, payload, type record, uuid } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useRef, useState } from "react";

import { CSS } from "@/platform/css";
import { binaryOptionsOf, numberOptionsOf } from "@/platform/icd/number";
import { Optional, Options } from "@/platform/icd/Options";
import { within } from "@/platform/icd/pointer";
import { Mapping } from "@/platform/icd/States";
import { isLinkable } from "@/platform/icd/words";

type Field = icd.BinaryField | icd.TextField | icd.JSONField;
type Encoding = "binary" | icd.TextFieldType | "json";
type FieldOf<E extends Encoding> = E extends "binary"
  ? icd.BinaryField
  : E extends "json"
    ? icd.JSONField
    : Extract<icd.TextField, { encoding: E }>;

const encodingOf = (field: Field): Encoding => {
  if ("encoding" in field) return field.encoding;
  return "type" in field ? "json" : "binary";
};

/** Marks an absent multiplexor in a select cell. */
const NONE = "none";

/** Renders a cell that edits its field through the form, given the field's path. */
type Cell<F extends Field> = (
  field: F,
  path: deep.Path<F>,
  props: Input.TableCellProps<string>,
) => ReactElement;

type Render<F extends Field> =
  | "name"
  | "text"
  | "number"
  | "optional"
  | "byteOrder"
  | "type"
  | "jsonType"
  | "multiplexor"
  | Cell<F>;

interface Column<F extends Field> {
  name: string;
  render: Render<F>;
  /** The column's width in rem. Omitted, it shares what the others leave. */
  width?: number;
  get(field: F): Input.TableCell;
  set(field: F, cell: Input.TableCell): F;
}

const name = <F extends Field>(): Column<F> => ({
  name: "Name",
  render: "name",
  width: 24,
  get: ({ name }) => name,
  set: (f, cell) => ({ ...f, name: String(cell) }),
});

const scale = <F extends Field>(): Column<F> => ({
  name: "Scale",
  render: "number",
  width: 11,
  get: ({ scale }) => scale,
  set: (f, cell) => ({ ...f, scale: Number(cell) }),
});

const offset = <F extends Field>(): Column<F> => ({
  name: "Offset",
  render: "number",
  width: 11,
  get: ({ offset }) => offset,
  set: (f, cell) => ({ ...f, offset: Number(cell) }),
});

const units = <F extends Field>(): Column<F> => ({
  name: "Units",
  render: "text",
  width: 11,
  get: ({ units }) => units,
  set: (f, cell) => ({ ...f, units: String(cell) }),
});

const multiplexor: Column<icd.BinaryField> = {
  name: "Multiplexor",
  render: "multiplexor",
  width: 18,
  get: ({ multiplexor }) => multiplexor ?? NONE,
  set: (f, cell) => ({ ...f, multiplexor: cell === NONE ? undefined : String(cell) }),
};

const parseIntegers = (text: string): number[] =>
  text
    .split(/[\s,]+/)
    .filter((part) => part !== "")
    .map(Number)
    .filter(Number.isInteger);

const multiplexValues: Column<icd.BinaryField> = {
  name: "Multiplex values",
  render: "text",
  width: 21,
  get: ({ multiplexValues }) => multiplexValues.join(", "),
  set: (f, cell) => ({ ...f, multiplexValues: parseIntegers(String(cell)) }),
};

const conversion = <F extends Field>(): Column<F>[] => [scale(), offset(), units()];

/** @returns the float that text names, or null when it names none. */
const toFloat = (text: string): number | null => {
  const value = Number(text);
  return Number.isNaN(value) && text !== "NaN" ? null : value;
};

/**
 * Sets the default that cell text names, or removes it when the text is blank. Text
 * that is not a number of the field's kind stays as typed: the form holds it, and Check
 * marks it as not valid.
 */
const withDefault = <F extends icd.BinaryField | icd.TextField>(
  field: F,
  text: string,
): F => {
  if (text === "") return { ...field, default: undefined };
  const float = !("kind" in field) || field.kind === "float";
  return { ...field, default: float ? (toFloat(text) ?? text) : text };
};

/** The default as text, empty when the field has none. */
const defaultColumn = <F extends icd.BinaryField | icd.TextField>(): Column<F> => ({
  name: "Default",
  render: "optional",
  width: 16,
  get: (f) => (f.default == null ? "" : String(f.default)),
  set: (f, cell) => withDefault(f, String(cell).trim()),
});

/**
 * A min or a max as text, empty when the field has none. Text that is not a number
 * stays as typed, as a default does.
 */
const limit = <F extends icd.BinaryField | icd.TextField>(
  name: string,
  key: "min" | "max",
): Column<F> => ({
  name,
  render: "optional",
  width: 11,
  get: (f) => (f[key] == null ? "" : String(f[key])),
  set: (f, cell) => {
    const text = String(cell).trim();
    return { ...f, [key]: text === "" ? undefined : (toFloat(text) ?? text) };
  },
});

const limits = <F extends icd.BinaryField | icd.TextField>(): Column<F>[] => [
  limit("Min", "min"),
  limit("Max", "max"),
];

/** The kinds a binary field can hold. */
type NumberKind = Extract<payload.Kind, "unsigned" | "integer" | "float">;

const NUMBER_KIND_NAMES: Record<NumberKind, string> = {
  unsigned: "Unsigned integer",
  integer: "Signed integer",
  float: "Float",
};

const BYTE_ORDER_NAMES: Record<icd.ByteOrder, string> = {
  little_endian: "Little endian",
  big_endian: "Big endian",
};

/** A JSON field type, with a timestamp named by its format. */
type JSONType = Exclude<payload.Kind, "timestamp"> | payload.TimeFormat;

const isTimeFormat = (type: JSONType): type is payload.TimeFormat =>
  payload.timeFormatZ.safeParse(type).success;

const isNumberKind = (type: JSONType): type is NumberKind => type in NUMBER_KIND_NAMES;

const JSON_TYPE_NAMES: Record<JSONType, string> = {
  ...NUMBER_KIND_NAMES,
  string: "String",
  boolean: "Boolean",
  json: "JSON",
  uuid: "UUID",
  bytes: "Bytes (base64)",
  iso8601: "Timestamp (ISO 8601)",
  unix_sec: "Timestamp (s)",
  unix_ms: "Timestamp (ms)",
  unix_us: "Timestamp (µs)",
  unix_ns: "Timestamp (ns)",
};

const jsonTypeOf = (field: icd.JSONField): JSONType =>
  field.type === "timestamp" ? field.timeFormat : field.type;

/** A binary field that becomes another kind keeps a default the kind holds exactly. */
const withBinaryKind = (field: icd.BinaryField, kind: NumberKind): icd.BinaryField => {
  const options = binaryOptionsOf(field, kind);
  switch (options.type) {
    case "float":
      return { ...field, kind: options.type, default: options.default };
    case "integer":
      return { ...field, kind: options.type, default: options.default };
    case "unsigned":
      return { ...field, kind: options.type, default: options.default };
  }
};

/**
 * Only a number field scales, so a field that stops being one drops its scaling. A
 * number field that becomes another number kind keeps the default that the new kind
 * holds exactly. A number or boolean field keeps its enumeration.
 */
const withJSONType = (field: icd.JSONField, type: JSONType): icd.JSONField => {
  const { key, name, pointer, units } = field;
  const base = { key, name, pointer, units, scale: 1, offset: 0 };
  const states = isLinkable(field) ? field.states : undefined;
  if (isTimeFormat(type))
    return {
      ...base,
      type: "timestamp",
      timeFormat: type,
      // The default holds a time, not its encoding, so it outlives a format change.
      default: field.type === "timestamp" ? field.default : undefined,
    };
  if (isNumberKind(type)) {
    const { scale, offset, min, max } = field;
    return {
      ...base,
      scale,
      offset,
      min,
      max,
      ...numberOptionsOf(field, type),
      states,
    };
  }
  if (type === "boolean") return { ...base, type, states };
  if (type === "string") return { ...base, type, enumValues: [] };
  return { ...base, type };
};

/** The cell holds the field's key, and its dialog edits the field. */
const options: Column<icd.JSONField> = {
  name: "Options",
  render: (field, path, { preview, variant, "aria-label": ariaLabel }) => (
    <Options
      path={path}
      field={field}
      preview={preview}
      variant={variant}
      aria-label={ariaLabel}
    />
  ),
  width: 30,
  get: ({ key }) => key,
  set: (f) => f,
};

const COLUMNS: { [E in Encoding]: Column<FieldOf<E>>[] } = {
  binary: [
    name(),
    {
      name: "Start bit",
      render: "number",
      width: 14,
      get: ({ startBit }) => startBit,
      set: (f, cell) => ({ ...f, startBit: Number(cell) }),
    },
    {
      name: "Bit length",
      render: "number",
      width: 14,
      get: ({ bitLength }) => bitLength,
      set: (f, cell) => ({ ...f, bitLength: Number(cell) }),
    },
    {
      name: "Byte order",
      render: "byteOrder",
      width: 22,
      get: ({ byteOrder }) => byteOrder,
      set: (f, cell) => ({ ...f, byteOrder: cell as icd.ByteOrder }),
    },
    {
      name: "Type",
      render: "type",
      width: 26,
      get: ({ kind }) => kind,
      set: (f, cell) => withBinaryKind(f, cell as NumberKind),
    },
    ...conversion<icd.BinaryField>(),
    ...limits<icd.BinaryField>(),
    defaultColumn(),
    multiplexor,
    multiplexValues,
  ],
  delimited: [
    name(),
    {
      name: "Position",
      render: "number",
      width: 13,
      get: ({ position }) => position,
      set: (f, cell) => ({ ...f, position: Number(cell) }),
    },
    ...conversion<icd.DelimitedTextField>(),
    ...limits<icd.DelimitedTextField>(),
    defaultColumn<icd.DelimitedTextField>(),
  ],
  tagged: [
    name(),
    {
      name: "Tag",
      render: "text",
      width: 14,
      get: ({ tag }) => tag,
      set: (f, cell) => ({ ...f, tag: String(cell) }),
    },
    ...conversion<icd.TaggedTextField>(),
    ...limits<icd.TaggedTextField>(),
    defaultColumn<icd.TaggedTextField>(),
  ],
  json: [
    name(),
    {
      name: "Pointer",
      render: "text",
      get: ({ pointer }) => pointer,
      set: (f, cell) => ({ ...f, pointer: String(cell) }),
    },
    {
      name: "Type",
      render: "jsonType",
      width: 34,
      get: jsonTypeOf,
      set: (f, cell) => withJSONType(f, cell as JSONType),
    },
    ...conversion<icd.JSONField>(),
    options,
  ],
};

const createJSON = (name: string, pointer: string): icd.JSONField => ({
  key: uuid.create(),
  name,
  scale: 1,
  offset: 0,
  units: "",
  type: "float",
  pointer,
});

const createBase = (name: string) => ({
  key: uuid.create(),
  name,
  scale: 1,
  offset: 0,
  units: "",
});

const createBinary = (name: string, startBit: number = 0): icd.BinaryField => ({
  ...createBase(name),
  startBit,
  bitLength: 8,
  byteOrder: "little_endian",
  kind: "unsigned",
  multiplexValues: [],
});

const createField = (
  encoding: Encoding,
  name: string = "",
  pointer: string = "",
): Field => {
  switch (encoding) {
    case "json":
      return createJSON(name, pointer);
    case "binary":
      return createBinary(name);
    case "delimited":
      return { ...createBase(name), encoding, position: 0 };
    case "tagged":
      return { ...createBase(name), encoding, tag: "" };
  }
};

/** @returns the pointer of a field named name: the name in lowercase, spaces as "_". */
const namePointer = (name: string): string => {
  const token = name.toLowerCase().replaceAll(" ", "_");
  return `/${token.replaceAll("~", "~0").replaceAll("/", "~1")}`;
};

/** @returns whether a field at one of pointers reads the value at pointer or in it. */
const pointerTaken = (pointers: string[], pointer: string): boolean =>
  pointers.some((p) => within(p, pointer));

/**
 * @returns a numbered name that no field takes, and the pointer of the same number,
 * which no field at one of pointers takes.
 */
const freeNameAndPointer = (
  names: string[],
  pointers: string[],
): { name: string; pointer: string } => {
  const taken = new Set(names);
  for (let i = names.length + 1; ; i++) {
    const name = `Field ${i}`;
    const pointer = namePointer(name);
    if (!taken.has(name) && !pointerTaken(pointers, pointer)) return { name, pointer };
  }
};

/** @returns whether pointer is the pointer of name, perhaps numbered "_n" from 2. */
const isNamePointer = (pointer: string, name: string): boolean => {
  const base = namePointer(name);
  if (pointer === base) return true;
  const n = pointer.startsWith(`${base}_`) ? pointer.slice(base.length + 1) : "";
  return /^\d+$/.test(n) && Number(n) >= 2;
};

/**
 * @returns the pointer that a rename of field to name moves it to, or undefined when
 * the pointer of field is not the pointer of its name. A pointer that another of fields
 * takes gets the lowest free suffix "_n", from 2.
 */
export const renamedPointer = (
  field: icd.JSONField,
  name: string,
  fields: icd.JSONField[],
): string | undefined => {
  if (!isNamePointer(field.pointer, field.name)) return undefined;
  const others = fields.filter(({ key }) => key !== field.key).map((f) => f.pointer);
  const base = namePointer(name);
  if (!pointerTaken(others, base)) return base;
  for (let n = 2; ; n++)
    if (!pointerTaken(others, `${base}_${n}`)) return `${base}_${n}`;
};

/** @returns a float field named apart from fields, at a pointer none of them reads. */
const createJSONField = (fields: icd.JSONField[]): icd.JSONField => {
  const { name, pointer } = freeNameAndPointer(
    fields.map((f) => f.name),
    fields.map((f) => f.pointer),
  );
  return createJSON(name, pointer);
};

/** @returns the bit after the highest bit of the payload that field reads. */
const endBit = ({ startBit, bitLength, byteOrder }: icd.BinaryField): number => {
  if (byteOrder !== "big_endian") return startBit + bitLength;
  // A big-endian field reads from its start bit down to bit 0, then on from bit 7 of
  // the next byte.
  const inFirst = (startBit % 8) + 1;
  if (bitLength <= inFirst) return startBit + 1;
  const bytes = Math.floor(startBit / 8) + 1 + Math.ceil((bitLength - inFirst) / 8);
  return 8 * bytes;
};

/**
 * @returns a field to add to a message with a free name. A text field reads the next
 * free position. A binary field reads 8 unsigned bits after the last bit read.
 */
export const createMessageField = (value: icd.Message["payload"]): Field => {
  if (value.format === "json") return createJSONField(value.fields);
  const { name } = freeNameAndPointer(
    value.fields.map((f) => f.name),
    [],
  );
  if (value.format === "binary")
    return createBinary(name, Math.max(0, ...value.fields.map(endBit)));
  const after = value.fields.flatMap((f) =>
    f.encoding === "delimited" ? [f.position + 1] : [],
  );
  return {
    ...createBase(name),
    encoding: "delimited",
    position: Math.max(0, ...after),
  };
};

/**
 * Rebuilds the fields a grid shows from its rows. Each row updates the field at its
 * index and keeps that field's key, which other fields and tasks reference. Only
 * changed cells apply, so a cell that resets others keeps its effect.
 */
const fieldsFromRows = (
  encoding: Encoding,
  columns: Column<Field>[],
  prevFields: Field[],
  prevRows: Input.TableCell[][],
  rows: Input.TableCell[][],
): Field[] =>
  rows.map((row, i) =>
    columns.reduce<Field>(
      (field, column, j) =>
        row[j] === prevRows[i]?.[j] ? field : column.set(field, row[j]),
      prevFields[i] ?? createField(encoding),
    ),
  );

/** A change to one of these picks a new union member, so it replaces the field. */
const DISCRIMINATORS = ["encoding", "type", "kind"] as const;

/**
 * Writes each changed property of a field as its own edit, so another client's edit to
 * a different property of the field survives.
 */
const writeField = (
  { set, remove }: Pick<Form.ContextValue, "set" | "remove">,
  entry: deep.Path<unknown>,
  prev: Field,
  next: Field,
): void => {
  const before: record.Unknown = prev;
  const after: record.Unknown = next;
  if (DISCRIMINATORS.some((d) => before[d] !== after[d])) return set(entry, next);
  for (const prop of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (deep.equal(before[prop], after[prop])) continue;
    if (after[prop] === undefined) remove(entry[prop]);
    else set(entry[prop], after[prop]);
  }
};

const selectColumn = (
  { name, width }: Column<Field>,
  index: number,
  resourceName: string,
  names: Record<string, string>,
): ReactElement<Input.TableColumnProps> => (
  <Input.TableColumn key={index} name={name} width={width} type="string">
    {({ value, onChange, preview, variant, "aria-label": ariaLabel }) => (
      <Select.Simple<string>
        resourceName={resourceName}
        value={value}
        onChange={onChange}
        preview={preview}
        variant="floating"
        triggerProps={{ variant, "aria-label": ariaLabel }}
      >
        {Object.entries(names).map(([key, label]) => (
          <Select.Item key={key} itemKey={key}>
            {label}
          </Select.Item>
        ))}
      </Select.Simple>
    )}
  </Input.TableColumn>
);

interface NameCellProps extends Input.TableCellProps<string> {
  path: deep.Target<string>;
}

/** The name of a field, which takes focus when the form asks it to. */
const NameCell = ({ path, ...rest }: NameCellProps): ReactElement => {
  const ref = useRef<HTMLInputElement>(null);
  Form.useFocusHandler(path, () => {
    ref.current?.focus();
    ref.current?.select();
  });
  return <Input.Text ref={ref} {...rest} />;
};

const renderColumn = (
  column: Column<Field>,
  index: number,
  fields: Field[],
  own: Field[],
  path: deep.Target<Field[]>,
): ReactElement<Input.TableColumnProps> => {
  const { name, render, width } = column;
  if (typeof render === "function")
    return (
      <Input.TableColumn key={index} name={name} width={width} type="string">
        {(props) => {
          const field = fields.find(({ key }) => key === props.value);
          if (field == null) throw new Error(`no field has the key ${props.value}`);
          return render(field, deep.widen(path)[field.key], props);
        }}
      </Input.TableColumn>
    );
  switch (render) {
    // A custom column gives the row, and so the path of the field.
    case "name":
      return (
        <Input.TableColumn<string>
          key={index}
          name={name}
          width={width}
          type="custom"
          empty=""
          parse={(text) => text}
        >
          {({ row, ...props }) => (
            <NameCell {...props} path={deep.widen(path)[own[row].key].name} />
          )}
        </Input.TableColumn>
      );
    case "number":
      return <Input.TableColumn key={index} name={name} width={width} />;
    case "text":
      return <Input.TableColumn key={index} name={name} width={width} type="string" />;
    case "optional":
      return (
        <Input.TableColumn key={index} name={name} width={width} type="string">
          {(props) => <Input.Text {...props} placeholder="None" onlyChangeOnBlur />}
        </Input.TableColumn>
      );
    case "type":
      return selectColumn(column, index, "type", NUMBER_KIND_NAMES);
    case "jsonType":
      return selectColumn(column, index, "type", JSON_TYPE_NAMES);
    case "byteOrder":
      return selectColumn(column, index, "byte order", BYTE_ORDER_NAMES);
    case "multiplexor":
      return selectColumn(column, index, "multiplexor", {
        [NONE]: "None",
        ...Object.fromEntries(fields.map(({ key, name }) => [key, name])),
      });
  }
};

const matchOwnField = (
  key: string | undefined,
  path: deep.Target<Field[]>,
  field: Field,
): boolean => key != null && deep.pathsMatch(key, `${String(path)}.${field.key}`);

export interface FieldsProps {
  /** The form path of the message's fields. */
  path: deep.Target<Field[]>;
  encoding: Encoding;
}

/** Edits the fields of one encoding in a message payload as a grid. */
export const Fields = ({ path, encoding }: FieldsProps): ReactElement => {
  const ctx = Form.useContext();
  const { push, remove } = Form.useFieldListUtils(path);
  const fields = Form.useFieldValue(path);
  const own = fields.filter((f) => encodingOf(f) === encoding);
  // The fields that the grid added, whose pointers follow a rename as in the task form.
  const [created, setCreated] = useState<string[]>([]);
  const followName = (prev: Field, next: Field): Field => {
    if (!("pointer" in prev) || !("pointer" in next) || !created.includes(prev.key))
      return next;
    if (next.name === prev.name || next.pointer !== prev.pointer) return next;
    const json = fields.filter((f): f is icd.JSONField => "pointer" in f);
    const pointer = renamedPointer(prev, next.name, json);
    return pointer == null ? next : { ...next, pointer };
  };
  const status = Form.useStatuses(path).find(({ key }) =>
    own.some((f) => matchOwnField(key, path, f)),
  );
  const columns = COLUMNS[encoding] as Column<Field>[];
  const rows = own.map((f) => columns.map((c) => c.get(f)));
  const handleChange = (next: Input.TableCell[][]) => {
    const updated = fieldsFromRows(encoding, columns, own, rows, next);
    const entries = deep.widen<unknown>(path);
    own.forEach((field, i) =>
      writeField(ctx, entries[field.key], field, followName(field, updated[i])),
    );
    if (updated.length <= own.length) return;
    const added = updated.slice(own.length);
    setCreated((prev) => [...prev, ...added.map(({ key }) => key)]);
    push(added);
  };
  const handleRemove = (index: number) => remove(own[index].key);
  // A paste adds several rows before any is stored. Each grid's first column is the
  // name.
  const createRow = (value: Input.TableCell[][]) => {
    const added = value.slice(own.length).map(([name]) => String(name));
    const { name, pointer } = freeNameAndPointer(
      [...fields.map((f) => f.name), ...added],
      fields.flatMap((f) => ("pointer" in f ? [f.pointer] : [])),
    );
    return columns.map((c) => c.get(createField(encoding, name, pointer)));
  };
  const failing = own.findIndex((f) => matchOwnField(status?.key, path, f));
  let helpText = status?.message;
  if (failing !== -1) helpText = `Field ${failing + 1}: ${helpText}`;
  return (
    <Flex.Box y gap="small" className={CSS.B("icd-fields")}>
      <Input.Table
        value={rows}
        onChange={handleChange}
        onRemove={handleRemove}
        createRow={createRow}
        resourceName="field"
        rowLabel={(i) => (i + 1).toString()}
        rowKey={(i) => own[i].key}
        preview={ctx.mode === "preview"}
      >
        {columns.map((column, i) => renderColumn(column, i, fields, own, path))}
      </Input.Table>
      {helpText != null && (
        <Input.HelpText variant={status?.variant}>{helpText}</Input.HelpText>
      )}
    </Flex.Box>
  );
};

export interface FieldsStatusProps {
  /** The form path of the message's fields. */
  path: deep.Target<unknown[]>;
}

/** Shows a problem with the fields of a message as a whole. */
export const FieldsStatus = ({ path }: FieldsStatusProps): ReactElement | null => {
  const status = Form.useStatuses(path).find(({ key }) => key === String(path));
  if (status == null) return null;
  return <Input.HelpText variant={status.variant}>{status.message}</Input.HelpText>;
};

const POINTER_INPUT_PROPS = { placeholder: "Whole document" } as const;

const FOCUSED_NAME_INPUT_PROPS = { autoFocus: true, selectOnFocus: true } as const;

interface ScaleControlProps extends Input.Control<number> {
  offset: deep.Target<number>;
}

/** The scale, with the offset beside it in the same control. */
const ScaleControl = ({ offset, ...rest }: ScaleControlProps): ReactElement => (
  <div className={CSS.BE("icd-fields", "scale")}>
    <Input.Numeric {...rest} />
    <Form.NumericField path={offset} label="Offset" padHelpText={false} />
  </div>
);

interface NamedSelectProps<K extends string> extends Input.Control<K> {
  resourceName: string;
  /** The name of each key, in the order that the select lists them. */
  names: Record<K, string>;
  preview?: boolean;
}

const NamedSelect = <K extends string>({
  resourceName,
  names,
  value,
  onChange,
  preview,
}: NamedSelectProps<K>): ReactElement => (
  <Select.Simple<K>
    resourceName={resourceName}
    value={value}
    onChange={onChange}
    variant="floating"
    allowNone={false}
    preview={preview}
  >
    {Object.entries<string>(names).map(([key, name]) => (
      <Select.Item key={key} itemKey={key}>
        {name}
      </Select.Item>
    ))}
  </Select.Simple>
);

interface ConversionProps {
  path: deep.Path<Pick<icd.TextField, "scale" | "offset" | "units">>;
  /** A command channel fills the field, so the scale and offset convert in reverse. */
  commanded?: boolean;
}

const WRITE_CONVERSION = "The task sends (value − offset) ÷ scale.";

/** The scale with the offset beside it, then the units. */
const Conversion = ({ path, commanded = false }: ConversionProps): ReactElement => (
  <>
    <Form.Field<number> path={path.scale} label="Scale" padHelpText={false}>
      {(p) => (
        <>
          <ScaleControl {...p} offset={path.offset} />
          {commanded && <Input.HelpText>{WRITE_CONVERSION}</Input.HelpText>}
        </>
      )}
    </Form.Field>
    <Form.TextField path={path.units} label="Units" padHelpText={false} />
  </>
);

export interface JSONFieldProps {
  /** The form path of the field. */
  path: deep.Path<icd.JSONField>;
  /** Actions in the header of the field's section. */
  actions?: ReactNode;
  /** Name takes focus when the field mounts. */
  autoFocus?: boolean;
  /** Called with each new name, while the form still holds the old one. */
  onNameChange?: (name: string) => void;
  /** A command channel fills the field, so the scale and offset convert in reverse. */
  commanded?: boolean;
  /** A write task sends the field, so its default can be now or random. */
  written?: boolean;
}

/**
 * Edits one field of a JSON message: its name, pointer, type, and conversion, then its
 * default and its enum mapping or enumeration when its kind has them.
 */
export const JSONField = ({
  path,
  actions,
  autoFocus = false,
  onNameChange,
  commanded = false,
  written = false,
}: JSONFieldProps): ReactElement => {
  const { get, set, mode } = Form.useContext();
  const field = Form.useFieldValue(path);
  const type = jsonTypeOf(field);
  const handleType = (next: JSONType) => {
    if (next !== type) set(path, withJSONType(get(path).value, next));
  };
  return (
    <Form.Section title="Field" actions={actions}>
      <Form.TextField
        path={path.name}
        label="Name"
        padHelpText={false}
        inputProps={autoFocus ? FOCUSED_NAME_INPUT_PROPS : undefined}
        onChange={onNameChange}
      />
      <Form.TextField
        path={path.pointer}
        label="Pointer"
        padHelpText={false}
        inputProps={POINTER_INPUT_PROPS}
      />
      <Input.Item label="Type" padHelpText={false}>
        <NamedSelect
          resourceName="type"
          names={JSON_TYPE_NAMES}
          value={type}
          onChange={handleType}
          preview={mode === "preview"}
        />
      </Input.Item>
      {isNumberKind(type) && <Conversion path={path} commanded={commanded} />}
      <Optional path={path} field={field} direction={written ? "write" : "read"} />
      <Mapping path={path} />
    </Form.Section>
  );
};

export interface TextFieldProps extends Pick<
  JSONFieldProps,
  "actions" | "autoFocus" | "commanded"
> {
  /** The form path of the field. */
  path: deep.Path<icd.TextField>;
  /** A write task sends the field, so its labels say how the task writes it. */
  written?: boolean;
}

/** A text field read the other way keeps its name, conversion, and limits. */
const withTextEncoding = (
  field: icd.TextField,
  encoding: icd.TextFieldType,
): icd.TextField => {
  const { key, name, scale, offset, units, min, max } = field;
  const base = { key, name, scale, offset, units, min, max, default: field.default };
  return encoding === "delimited"
    ? { ...base, encoding, position: 0 }
    : { ...base, encoding, tag: "" };
};

/** Edits one field of a text message: its name, where it sits, and its conversion. */
export const TextField = ({
  path,
  actions,
  autoFocus = false,
  commanded = false,
  written = false,
}: TextFieldProps): ReactElement => {
  const { get, set, mode } = Form.useContext();
  const encoding = Form.useFieldValue(path.encoding);
  const handleEncoding = (next: icd.TextFieldType) => {
    if (next !== encoding) set(path, withTextEncoding(get(path).value, next));
  };
  return (
    <Form.Section title="Field" actions={actions}>
      <Form.TextField
        path={path.name}
        label="Name"
        padHelpText={false}
        inputProps={autoFocus ? FOCUSED_NAME_INPUT_PROPS : undefined}
      />
      <Input.Item label={written ? "Written by" : "Read by"} padHelpText={false}>
        <Select.Buttons<icd.TextFieldType>
          value={encoding}
          onChange={handleEncoding}
          disabled={mode === "preview"}
        >
          <Select.Item<icd.TextFieldType> itemKey="delimited">Position</Select.Item>
          <Select.Item<icd.TextFieldType> itemKey="tagged">Tag</Select.Item>
        </Select.Buttons>
      </Input.Item>
      {encoding === "delimited" ? (
        <Form.NumericField
          path={deep.variant(path, "encoding", "delimited").position}
          label="Position"
          padHelpText={false}
        />
      ) : (
        <Form.TextField
          path={deep.variant(path, "encoding", "tagged").tag}
          label="Tag"
          padHelpText={false}
        />
      )}
      <Conversion path={path} commanded={commanded} />
    </Form.Section>
  );
};

export interface BinaryFieldProps extends Pick<
  JSONFieldProps,
  "actions" | "autoFocus" | "commanded"
> {
  /** The form path of the field. */
  path: deep.Path<icd.BinaryField>;
}

/** Edits one field of a binary message: its name, bits, type, and conversion. */
export const BinaryField = ({
  path,
  actions,
  autoFocus = false,
  commanded = false,
}: BinaryFieldProps): ReactElement => {
  const { get, set, mode } = Form.useContext();
  const kind = Form.useFieldValue(path.kind);
  const handleKind = (next: NumberKind) => {
    if (next !== kind) set(path, withBinaryKind(get(path).value, next));
  };
  return (
    <Form.Section title="Field" actions={actions}>
      <Form.TextField
        path={path.name}
        label="Name"
        padHelpText={false}
        inputProps={autoFocus ? FOCUSED_NAME_INPUT_PROPS : undefined}
      />
      <Form.NumericField path={path.startBit} label="Start bit" padHelpText={false} />
      <Form.NumericField path={path.bitLength} label="Bit length" padHelpText={false} />
      <Form.Field<icd.ByteOrder>
        path={path.byteOrder}
        label="Byte order"
        padHelpText={false}
      >
        {(p) => (
          <NamedSelect {...p} resourceName="byte order" names={BYTE_ORDER_NAMES} />
        )}
      </Form.Field>
      <Input.Item label="Type" padHelpText={false}>
        <NamedSelect
          resourceName="type"
          names={NUMBER_KIND_NAMES}
          value={kind}
          onChange={handleKind}
          preview={mode === "preview"}
        />
      </Input.Item>
      <Conversion path={path} commanded={commanded} />
    </Form.Section>
  );
};
