// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, icd } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { ICD as PICD } from "@synnaxlabs/pluto";
import {
  bounds,
  DataType,
  deep,
  type payload,
  primitive,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { type FC, type ReactElement, type ReactNode, useState } from "react";

import { CSS } from "@/platform/css";
import { defaultDataType, encodes, valueKind } from "@/platform/icd/dataType";
import {
  BinaryField,
  JSONField,
  renamedPointer,
  TextField,
} from "@/platform/icd/Fields";
import { formatOf, heldMessage, useFormats } from "@/platform/icd/Formats";
import { OpenInEditor } from "@/platform/icd/OpenInEditor";
import { DefaultText } from "@/platform/icd/Options";
import { rawBounds } from "@/platform/icd/range";
import { type Field, fieldsPath, jsonFields } from "@/platform/icd/read";
import { useStartValue, WordValue } from "@/platform/icd/States";
import { ValueField } from "@/platform/icd/ValueField";
import { hasWords } from "@/platform/icd/words";
import {
  channeled,
  channelField,
  select,
  unselected,
} from "@/platform/icd/write/write";
import { Task } from "@/platform/task";

/** What fills a field: a command channel, a fixed value, or the field's default. */
type Mode = icd.WriteBindingType | "default";

/** @returns the number in b nearest zero, or zero when b holds none. */
const nearZero = (b: bounds.Bounds): number =>
  b.lower > b.upper ? 0 : bounds.clamp(b, 0);

/** @returns the whole numbers of b, at or above floor. */
const whole = ({ lower, upper }: bounds.Bounds, floor = -Infinity): bounds.Bounds => ({
  lower: Math.max(Math.ceil(lower), floor),
  upper: Math.floor(upper),
});

/**
 * The fixed value that a field starts with: start, the value of the first entry of a
 * field with words, or else one the Core accepts when one fits.
 */
const INITIAL_VALUES: {
  [K in payload.Kind]: (
    field: Field,
    start?: number,
  ) => Extract<icd.WriteValue, { type: K }>;
} = {
  float: (f, start) => ({ type: "float", value: start ?? nearZero(rawBounds(f)) }),
  integer: (f, start) => ({
    type: "integer",
    value: String(start ?? nearZero(whole(rawBounds(f)))),
  }),
  unsigned: (f, start) => ({
    type: "unsigned",
    value: String(start ?? nearZero(whole(rawBounds(f), 0))),
  }),
  string: () => ({ type: "string", value: "" }),
  boolean: (_, start) => ({ type: "boolean", value: start != null && start !== 0 }),
  timestamp: () => ({
    type: "timestamp",
    value: TimeStamp.now().truncate(TimeSpan.SECOND),
  }),
  json: () => ({ type: "json", value: "null" }),
  uuid: () => ({ type: "uuid", value: uuid.create() }),
  bytes: () => ({ type: "bytes", value: "" }),
};

const hiddenDataTypes = (field: Field): DataType[] =>
  DataType.ALL.filter((dt) => !encodes(field, dt.toString()));

interface FieldSectionProps {
  payload: deep.Path<icd.Message["payload"]>;
  field: icd.FieldKey;
  commanded: boolean;
  autoFocus: boolean;
  onNameChange?: (name: string) => void;
  actions: ReactNode;
}

const FIELD_SECTIONS: Record<
  payload.Format,
  (props: FieldSectionProps) => ReactElement
> = {
  json: ({ payload, field, ...rest }) => (
    <JSONField
      path={deep.variant(payload, "format", "json").fields[field]}
      {...rest}
      written
    />
  ),
  text: ({ payload, field, commanded, actions, autoFocus }) => (
    <TextField
      path={deep.variant(payload, "format", "text").fields[field]}
      commanded={commanded}
      actions={actions}
      autoFocus={autoFocus}
      written
    />
  ),
  binary: ({ payload, field, commanded, actions, autoFocus }) => (
    <BinaryField
      path={deep.variant(payload, "format", "binary").fields[field]}
      commanded={commanded}
      actions={actions}
      autoFocus={autoFocus}
    />
  ),
};

const ONLY_CHANNEL_HELP = "A message needs at least one field on a channel.";

const UNSENT_HELP =
  "A fixed multiplexor does not select this field, so the task does not send it.";

const UNSELECTED_CHANNEL_HELP =
  "A fixed multiplexor does not select this field, so it cannot take a channel.";

const STALE_VALUE_HELP = "The type of this field changed, so its value no longer fits.";

const REFUSED_VALUE_HELP = `This value selects no field on a channel. ${ONLY_CHANNEL_HELP}`;

const REFUSED_DEFAULT_HELP = `The default of this field selects no field on a channel. ${ONLY_CHANNEL_HELP}`;

const NO_DEFAULT_HELP = "This field has no default, so it needs a channel or a value.";

interface MultiplexorValueProps {
  value: string;
  onChange: (value: string) => void;
  preview: boolean;
  /** Says why the form does not save value. */
  error?: string;
}

/**
 * Edits the fixed value of a multiplexor, whose edit can change every binding. It
 * commits on blur, so a partly typed value never moves a channel.
 */
const MultiplexorValue = ({
  value,
  onChange,
  preview,
  error,
}: MultiplexorValueProps): ReactElement => (
  <Input.Item
    label="Value"
    padHelpText={false}
    helpText={error}
    status={error == null ? undefined : "error"}
  >
    <Input.Text value={value} onChange={onChange} preview={preview} onlyChangeOnBlur />
  </Input.Item>
);

/** A fixed value or a default of a multiplexor that the Core would refuse. */
interface Refused {
  /** The fixed value, or none when the multiplexor sends its default. */
  binding?: Extract<icd.WriteBinding, { type: "value" }>;
}

export interface FieldDetailsProps {
  /** The bindings of the message that the target sends. */
  path: deep.Path<icd.WriteBinding[]>;
  /** The ICD of the message, which an enclosing WithFormats opens. */
  icdKey: icd.Key;
  message: icd.MessageKey;
  field: icd.FieldKey;
  /** The name of the command channel that deploying creates for the field. */
  channelName: string;
  /** The stored channel that deploying keeps when the field has none, or 0. */
  stored?: channel.Key;
  /** Deploying creates no channel, because the target is disabled. */
  skipped?: boolean;
  /** The name of the field takes the focus on mount. */
  autoFocus?: boolean;
  /**
   * The task form created the field, so a rename moves its pointer while the pointer
   * is the pointer of its name.
   */
  created?: boolean;
}

/**
 * The format of a field, which each edit saves to the ICD at once, then what fills the
 * field: a command channel, a fixed value, or its default.
 */
export const FieldDetails: FC<FieldDetailsProps> = ({
  path,
  icdKey,
  message,
  field: key,
  channelName,
  stored = 0,
  skipped = false,
  autoFocus = false,
  created = false,
}) => {
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const formats = useFormats();
  const format = formatOf(formats, icdKey);
  const payloadPath = PICD.formPath.messages[message].payload;
  const field = PForm.useFieldValue(fieldsPath(message)[key], { ctx: format });
  const json = "pointer" in field ? field : null;
  const start = useStartValue(json);
  const bindings = PForm.useFieldValue(path);
  const i = bindings.findIndex((b) => b.field === key);
  const binding = i >= 0 ? bindings[i] : undefined;
  const bound = binding != null;
  const valuePath = deep.variant(path[i], "type", "value").value;
  const shown =
    binding?.type === "channel" && primitive.isNonZero(binding.channel)
      ? binding.channel
      : stored;
  // The Core refuses a message that puts no field on a channel.
  const only =
    binding?.type === "channel" &&
    bindings.filter(({ type }) => type === "channel").length === 1;
  const payload = PForm.useFieldValue(payloadPath, { ctx: format });
  const unsent = payload.format === "binary" && unselected(payload, bindings).has(key);
  const multiplexes =
    payload.format === "binary" && payload.fields.some((f) => f.multiplexor === key);
  const [refused, setRefused] = useState<Refused | null>(null);
  // A refused binding shows, but stays unsaved, until the next edit.
  const current = refused == null ? binding : refused.binding;
  const fixed = current?.type === "value" ? current.value.type : null;
  // The Core takes a fixed value only of the kind of its field, sent or not.
  const stale = fixed != null && fixed !== valueKind(field);
  // A multiplexor holds a whole number.
  const multiplexor =
    multiplexes &&
    current?.type === "value" &&
    (current.value.type === "unsigned" || current.value.type === "integer")
      ? current.value
      : null;
  // An edit of a multiplexor also moves the channels to the fields that it selects.
  const setBindings = (next: icd.WriteBinding[]) => {
    const held = multiplexes ? heldMessage(formats, icdKey, message) : null;
    if (multiplexes && held == null)
      throw new Error(`ICD ${icdKey} has no message ${message}`);
    const selected = held == null ? next : select(held, next);
    // The Core refuses a write with no channel on a field that it sends.
    if (held != null && channeled(held, bindings) && !channeled(held, selected)) {
      const own = next.find((b) => b.field === key);
      setRefused({ binding: own?.type === "value" ? own : undefined });
      return;
    }
    setRefused(null);
    set(path, selected);
  };
  const put = (next: icd.WriteBinding) =>
    setBindings(bound ? bindings.with(i, next) : [...bindings, next]);
  const handleMode = (mode: Mode) => {
    const others = bindings.filter((b) => b.field !== key);
    if (mode === "default") {
      setBindings(others);
      return;
    }
    put(
      mode === "channel"
        ? { type: "channel", field: key, channel: 0 }
        : {
            type: "value",
            field: key,
            value: INITIAL_VALUES[valueKind(field)](field, start),
          },
    );
  };
  const rename = (renamed: icd.JSONField, name: string) => {
    const pointer = renamedPointer(
      renamed,
      name,
      jsonFields(heldMessage(formats, icdKey, message)),
    );
    if (pointer != null)
      format.set(
        deep.variant(payloadPath, "format", "json").fields[key].pointer,
        pointer,
      );
  };
  const modes = (
    <Select.Buttons<Mode>
      value={current?.type ?? "default"}
      onChange={handleMode}
      preview={isPreview}
      size="small"
    >
      <Select.Item<Mode> itemKey="channel">Channel</Select.Item>
      <Select.Item<Mode> itemKey="value" disabled={only}>
        Value
      </Select.Item>
      {field.default != null && (
        <Select.Item<Mode> itemKey="default" disabled={only}>
          Default
        </Select.Item>
      )}
    </Select.Buttons>
  );
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <PForm.Sections>
        <PForm.Form<typeof PICD.formSchema> {...format}>
          {FIELD_SECTIONS[payload.format]({
            payload: payloadPath,
            field: key,
            commanded: binding?.type === "channel",
            autoFocus,
            onNameChange:
              created && json != null ? (name) => rename(json, name) : undefined,
            actions: (
              <OpenInEditor icdKey={icdKey} message={message} field={field.key} />
            ),
          })}
        </PForm.Form>
        <PForm.Section
          title="Source"
          actions={
            unsent
              ? binding?.type === "channel" &&
                !isPreview && (
                  <Button.Button
                    variant="text"
                    size="small"
                    onClick={() => set(path, bindings.toSpliced(i, 1))}
                    disabled={only}
                  >
                    Remove channel
                  </Button.Button>
                )
              : modes
          }
          role="group"
          aria-label="Source"
        >
          {unsent &&
            (binding?.type === "channel" ? (
              <Text.Text status="error">{UNSELECTED_CHANNEL_HELP}</Text.Text>
            ) : (
              <Text.Text color={9}>{UNSENT_HELP}</Text.Text>
            ))}
          {only && (
            <Text.Text level="small" color={9}>
              {ONLY_CHANNEL_HELP}
            </Text.Text>
          )}
          {!unsent && current?.type === "channel" && (
            <>
              <Task.ChannelNameField
                channel={shown}
                defaultName={channelName}
                skipped={skipped}
              />
              <Task.Payload.DataTypeField
                path={deep.variant(path[i], "type", "channel").dataType}
                channel={shown}
                defaultDataType={defaultDataType(field)}
                hideDataTypes={hiddenDataTypes(field)}
              />
            </>
          )}
          {stale && (
            <Flex.Box x align="center" justify="between">
              <Text.Text status="error">{STALE_VALUE_HELP}</Text.Text>
              {!isPreview && (
                <Button.Button
                  variant="text"
                  size="small"
                  onClick={() => handleMode("value")}
                >
                  Reset value
                </Button.Button>
              )}
            </Flex.Box>
          )}
          {!unsent &&
            !stale &&
            current?.type === "value" &&
            (json != null && hasWords(json) ? (
              <WordValue
                path={deep.variant(valuePath, "type", json.type).value}
                field={json}
                label="Value"
              />
            ) : multiplexor != null ? (
              <MultiplexorValue
                value={multiplexor.value}
                onChange={(value) =>
                  put({
                    type: "value",
                    field: key,
                    value: { type: multiplexor.type, value },
                  })
                }
                preview={isPreview}
                error={refused == null ? undefined : REFUSED_VALUE_HELP}
              />
            ) : (
              <ValueField type={valueKind(field)} path={valuePath.value} />
            ))}
          {!unsent &&
            current == null &&
            (refused != null ? (
              <Text.Text status="error">{REFUSED_DEFAULT_HELP}</Text.Text>
            ) : field.default == null ? (
              // The Core refuses a sent field with no binding and no default.
              <Text.Text status="error">{NO_DEFAULT_HELP}</Text.Text>
            ) : (
              <Text.Text color={9}>
                Sends its default,{" "}
                {"pointer" in field ? (
                  <DefaultText field={field} />
                ) : (
                  String(field.default)
                )}
                .
              </Text.Text>
            ))}
        </PForm.Section>
      </PForm.Sections>
    </Flex.Box>
  );
};

export interface ChannelErrorProps {
  /** The bindings of the message that the target sends. */
  path: deep.Path<icd.WriteBinding[]>;
  /** The message in the ICD, or null when the ICD has no message with its key. */
  message: icd.Message | null;
}

/**
 * Shows an error when no field that a target sends is on a channel, so the task cannot
 * start, and offers to put one on a channel. Place it under the MessageError of the
 * target.
 */
export const ChannelError = ({
  path,
  message,
}: ChannelErrorProps): ReactElement | null => {
  const { set } = PForm.useContext();
  const isPreview = Task.useIsPreview();
  const bindings = PForm.useFieldValue(path);
  if (message == null || channeled(message, bindings)) return null;
  const first = channelField(message, bindings);
  if (first == null) return null;
  const handleClick = () =>
    set(
      path,
      select(message, [
        { type: "channel", field: first.key, channel: 0 },
        ...bindings.filter(({ field }) => field !== first.key),
      ]),
    );
  return (
    <Flex.Box x align="center" justify="between">
      <Status.Summary
        variant="error"
        message="This message sends no field on a channel"
        description={`${ONLY_CHANNEL_HELP} The task cannot start until one is.`}
        center={false}
      />
      {!isPreview && (
        <Button.Button variant="text" size="small" onClick={handleClick}>
          Put {first.name} on a channel
        </Button.Button>
      )}
    </Flex.Box>
  );
};
