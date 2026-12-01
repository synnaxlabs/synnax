// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/Options.css";

import type { enumeration, icd } from "@synnaxlabs/client";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Enumeration } from "@synnaxlabs/pluto";
import { deep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";
import { CONSTANT_ZERO_DEFAULTS, ZERO_DEFAULTS } from "@/platform/icd/default";
import {
  hasWords,
  isLinkable,
  Mapping,
  RAW_VALUES,
  useStartValue,
  type Worded,
  WordValue,
} from "@/platform/icd/States";
import { ValueField } from "@/platform/icd/ValueField";
import { wordOf } from "@/platform/icd/words";

/** A JSON field of a kind with a default and an enum mapping. */
type Mappable =
  | icd.FloatJSONField
  | icd.IntegerJSONField
  | icd.UnsignedJSONField
  | icd.StringJSONField
  | icd.BooleanJSONField;

type Type = icd.JSONField["type"];

const MAPPABLE: Record<Mappable["type"], true> = {
  float: true,
  integer: true,
  unsigned: true,
  string: true,
  boolean: true,
};

const isMappable = (field: icd.JSONField): field is Mappable => field.type in MAPPABLE;

/** A JSON field of a kind with a min and a max. */
type Limited = icd.FloatJSONField | icd.IntegerJSONField | icd.UnsignedJSONField;

const LIMITED: Record<Limited["type"], true> = {
  float: true,
  integer: true,
  unsigned: true,
};

const isLimited = (field: icd.JSONField): field is Limited => field.type in LIMITED;

const TIMESTAMP_DEFAULTS: Record<icd.TimestampDefaultType, () => icd.TimestampDefault> =
  {
    now: () => ({ type: "now" }),
    constant: () => ({
      type: "constant",
      value: TimeStamp.now().truncate(TimeSpan.SECOND),
    }),
  };

const UUID_DEFAULTS: Record<icd.UUIDDefaultType, () => icd.UUIDDefault> = {
  random: () => ({ type: "random" }),
  constant: () => ({ type: "constant", value: uuid.create() }),
};

/**
 * @returns the default of the field as text, or null when it has none. Given the
 * entries of its enumeration, a field with words shows the word of its default.
 */
const formatDefault = (
  field: icd.JSONField,
  entries?: enumeration.Entry[],
): string | null => {
  if (field.default == null) return null;
  const word =
    entries != null && hasWords(field)
      ? wordOf(field.states.words, entries, Number(field.default))
      : undefined;
  if (word != null) return word;
  switch (field.type) {
    case "string":
    case "bytes":
      return JSON.stringify(field.default);
    case "boolean":
      return field.default ? "True" : "False";
    case "timestamp":
      return field.default.type === "now"
        ? "Now"
        : field.default.value.toString("dateTime", "local");
    case "uuid":
      return field.default.type === "random" ? "Random" : field.default.value;
    default:
      return String(field.default);
  }
};

interface WordDefaultProps {
  field: Worded;
}

const WordDefault = ({ field }: WordDefaultProps): ReactNode => {
  const { data } = Enumeration.useResult({ key: field.states.enumeration });
  return formatDefault(field, data?.entries);
};

export interface DefaultTextProps {
  field: icd.JSONField;
}

/** Shows the default of the field as text. A field with words shows the word. */
export const DefaultText = ({ field }: DefaultTextProps): ReactNode =>
  hasWords(field) ? <WordDefault field={field} /> : formatDefault(field);

/**
 * @returns what the field's options set, apart from a linked enumeration, or null when
 * they set nothing.
 */
const summarize = (
  field: icd.JSONField,
  entries?: enumeration.Entry[],
): string | null => {
  const parts: string[] = [];
  const shown = formatDefault(field, entries);
  if (shown != null) parts.push(`Default ${shown}`);
  if (field.min != null) parts.push(`Min ${field.min}`);
  if (field.max != null) parts.push(`Max ${field.max}`);
  const count = isMappable(field) ? field.enumValues.length : 0;
  if (count > 0) parts.push(`${count} ${count === 1 ? "mapping" : "mappings"}`);
  return parts.length > 0 ? parts.join(", ") : null;
};

const OPTIONAL_INPUT_PROPS = {
  tooltip: "Write the default when the document has no value.",
} as const;

interface DefaultProps {
  path: deep.Path<icd.JSONField>;
  type: Type;
  /** Whether the default must be constant, as for a field that a read fills. */
  constant: boolean;
}

interface TimestampDefaultProps extends Pick<DefaultProps, "constant"> {
  path: deep.Path<icd.TimestampDefault>;
}

/**
 * Edits whether a timestamp default is now, and its time when it is constant. A default
 * that must be constant shows only its time, unless it is now.
 */
const TimestampDefault = ({ path, constant }: TimestampDefaultProps): ReactElement => {
  const { type } = Form.useFieldValue(path);
  if (constant && type === "constant")
    return (
      <ValueField
        type="timestamp"
        path={deep.variant(path, "type", type).value}
        label="Default"
      />
    );
  return (
    <>
      <Form.Field<icd.TimestampDefault> path={path} label="Default" padHelpText={false}>
        {({ value, onChange, preview }) => (
          <Select.Buttons<icd.TimestampDefaultType>
            value={value.type}
            onChange={(next: icd.TimestampDefaultType) =>
              onChange(TIMESTAMP_DEFAULTS[next]())
            }
            preview={preview}
          >
            <Select.Item<icd.TimestampDefaultType> itemKey="now">Now</Select.Item>
            <Select.Item<icd.TimestampDefaultType> itemKey="constant">
              Constant
            </Select.Item>
          </Select.Buttons>
        )}
      </Form.Field>
      {type === "constant" && (
        <ValueField type="timestamp" path={deep.variant(path, "type", type).value} />
      )}
    </>
  );
};

interface UUIDDefaultProps extends Pick<DefaultProps, "constant"> {
  path: deep.Path<icd.UUIDDefault>;
}

/**
 * Edits whether a UUID default is random, and its UUID when it is constant. A default
 * that must be constant shows only its UUID, unless it is random.
 */
const UUIDDefault = ({ path, constant }: UUIDDefaultProps): ReactElement => {
  const { type } = Form.useFieldValue(path);
  if (constant && type === "constant")
    return (
      <ValueField
        type="uuid"
        path={deep.variant(path, "type", type).value}
        label="Default"
      />
    );
  return (
    <>
      <Form.Field<icd.UUIDDefault> path={path} label="Default" padHelpText={false}>
        {({ value, onChange, preview }) => (
          <Select.Buttons<icd.UUIDDefaultType>
            value={value.type}
            onChange={(next: icd.UUIDDefaultType) => onChange(UUID_DEFAULTS[next]())}
            preview={preview}
          >
            <Select.Item<icd.UUIDDefaultType> itemKey="random">Random</Select.Item>
            <Select.Item<icd.UUIDDefaultType> itemKey="constant">Constant</Select.Item>
          </Select.Buttons>
        )}
      </Form.Field>
      {type === "constant" && (
        <ValueField type="uuid" path={deep.variant(path, "type", type).value} />
      )}
    </>
  );
};

/** Edits the default of the field's kind. */
const Default = ({ path, type, constant }: DefaultProps): ReactElement => {
  if (type === "timestamp")
    return (
      <TimestampDefault
        path={deep.present(deep.variant(path, "type", type).default)}
        constant={constant}
      />
    );
  if (type === "uuid")
    return (
      <UUIDDefault
        path={deep.present(deep.variant(path, "type", type).default)}
        constant={constant}
      />
    );
  return (
    <ValueField
      type={type}
      path={deep.variant(path, "type", type).default}
      label="Default"
    />
  );
};

export interface OptionalProps {
  path: deep.Path<icd.JSONField>;
  field: icd.JSONField;
  /**
   * The kind of task that uses the field. A read fills only from a constant default.
   * Absent when tasks of both kinds can use it.
   */
  direction?: "read" | "write";
}

/**
 * Edits whether a field is optional, and its default when it is. An optional field
 * starts with the zero of its type, which is constant unless only a write uses it. A
 * field with words starts at the value of its first entry that has a word.
 */
export const Optional = ({ path, field, direction }: OptionalProps): ReactElement => {
  const { set, remove, mode } = Form.useContext();
  const defaultPath = deep.variant(path, "type", field.type).default;
  const zeros = direction === "write" ? ZERO_DEFAULTS : CONSTANT_ZERO_DEFAULTS;
  const start = useStartValue(field);
  const handleOptional = (optional: boolean) => {
    if (!optional) return remove(defaultPath);
    set(
      defaultPath,
      hasWords(field) && start != null
        ? RAW_VALUES[field.type](start)
        : zeros[field.type],
    );
  };
  return (
    <>
      <Input.Item label="Optional" padHelpText={false}>
        <Input.Checkbox
          value={field.default != null}
          onChange={handleOptional}
          preview={mode === "preview"}
          {...OPTIONAL_INPUT_PROPS}
        />
      </Input.Item>
      {field.default != null &&
        (hasWords(field) ? (
          <WordValue
            path={deep.variant(path, "type", field.type).default}
            field={field}
            label="Default"
          />
        ) : (
          <Default path={path} type={field.type} constant={direction === "read"} />
        ))}
    </>
  );
};

interface LimitProps {
  path: deep.Target<number | undefined>;
  label: string;
}

/** Edits a min or a max. Clearing it removes the limit. */
const Limit = ({ path, label }: LimitProps): ReactElement => {
  const { set, remove, mode } = Form.useContext();
  const state = Form.useFieldState(path, { optional: true });
  return (
    <Input.Item
      label={label}
      padHelpText={false}
      helpText={state?.status.message}
      status={state?.status.variant}
    >
      <Input.Numeric
        value={state?.value}
        onChange={(v) => set(path, v)}
        onClear={() => remove(path)}
        placeholder="None"
        aria-label={label}
        preview={mode === "preview"}
      />
    </Input.Item>
  );
};

/** Edits the min and max of a number field: the values that a write task accepts. */
const Limits = ({ path, field }: OptionalProps): ReactElement | null =>
  isLimited(field) ? (
    <>
      <Limit path={path.min} label="Min" />
      <Limit path={path.max} label="Max" />
    </>
  ) : null;

const OptionsForm = ({ path, field }: OptionalProps): ReactElement => (
  <Form.Sections>
    <Form.Section>
      <Optional path={path} field={field} />
      <Limits path={path} field={field} />
      <Mapping path={path} />
    </Form.Section>
  </Form.Sections>
);

interface SummaryProps {
  text: string | null;
  icon?: ReactElement;
}

const Summary = ({ text, icon }: SummaryProps): ReactElement => (
  <Text.Text
    el="span"
    overflow="fade"
    className={CSS.cls(
      CSS.BE("icd-options", "summary"),
      text == null && CSS.BEM("icd-options", "summary", "empty"),
    )}
  >
    {icon}
    {text ?? "None"}
  </Text.Text>
);

interface LinkedSummaryProps {
  field: icd.JSONField;
  enumeration: enumeration.Key;
}

/**
 * Leads the summary with the name of the linked enumeration, or "Enumeration" before
 * the name loads.
 */
const LinkedSummary = ({ field, enumeration }: LinkedSummaryProps): ReactElement => {
  const { data } = Enumeration.useResult({ key: enumeration });
  const name = data?.name ?? "Enumeration";
  const summary = summarize(field, data?.entries);
  return (
    <Summary
      icon={<Icon.Enumeration />}
      text={summary == null ? name : `${name}, ${summary}`}
    />
  );
};

export interface OptionsProps extends Pick<
  Input.TableCellProps,
  "preview" | "variant" | "aria-label"
> {
  /** The form path of the field. */
  path: deep.Path<icd.JSONField>;
  field: icd.JSONField;
}

/**
 * A grid cell that sums up the default, the min and max, and the enum mapping or the
 * enumeration of a JSON field, and opens a dialog that edits them. A read-only field
 * that sets none of them shows "None" and opens nothing.
 */
export const Options = ({
  path,
  field,
  preview,
  variant,
  "aria-label": ariaLabel,
}: OptionsProps): ReactElement => {
  const summary = summarize(field);
  const linked = isLinkable(field) ? field.states?.enumeration : undefined;
  const opens = preview !== true || summary != null || linked != null;
  return (
    <Dialog.Frame variant="floating">
      <Dialog.Trigger
        variant={variant}
        preview={!opens}
        aria-label={ariaLabel}
        className={CSS.BE("icd-options", "trigger")}
      >
        {linked == null ? (
          <Summary text={summary} />
        ) : (
          <LinkedSummary field={field} enumeration={linked} />
        )}
      </Dialog.Trigger>
      <Dialog.Dialog className={CSS.BE("icd-options", "dialog")}>
        <OptionsForm path={path} field={field} />
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
