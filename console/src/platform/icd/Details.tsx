// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type icd, type scale } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Channel, ICD } from "@synnaxlabs/pluto";
import { deep, type payload } from "@synnaxlabs/x";
import {
  createContext,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useContext,
} from "react";

import { CSS } from "@/platform/css";
import {
  keptChannels,
  type MessagePlan,
  newChannelName,
} from "@/platform/icd/configure";
import { converts, defaultDataType, takesScale } from "@/platform/icd/dataType";
import { BinaryField, FieldsStatus, JSONField, TextField } from "@/platform/icd/Fields";
import { type FormatForm, useFormats } from "@/platform/icd/Formats";
import { FormattedField, orError, parseUnsigned } from "@/platform/icd/FormattedField";
import { Identifier, IdentifierFields } from "@/platform/icd/Identifier";
import { Match } from "@/platform/icd/Match";
import { OpenInEditor } from "@/platform/icd/OpenInEditor";
import { usePlan } from "@/platform/icd/Plans";
import {
  type Field,
  fieldsPath,
  givesTime,
  hiddenDataTypes,
  jsonFields,
  type ReadSource,
  type TreeField,
  withTime,
  writeFields,
} from "@/platform/icd/read";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

export interface AddFieldProps {
  onClick: () => void;
  disabled?: boolean;
}

export const AddField = ({
  onClick,
  disabled = false,
}: AddFieldProps): ReactElement | null => {
  const isPreview = Task.useIsPreview();
  if (isPreview) return null;
  return (
    <Button.Button variant="text" size="small" onClick={onClick} disabled={disabled}>
      <Icon.Add />
      Add field
    </Button.Button>
  );
};

/**
 * @returns the channel and default name that the channel name of a field shows: the
 * name that deploying gives a channel it creates, the channel it keeps, or the field's
 * own channel.
 */
const previewOf = (
  plan: MessagePlan | undefined,
  key: string,
  ch: channel.Key,
  defaultName: string,
): { channel: channel.Key; defaultName: string } => {
  if (plan == null) return { channel: ch, defaultName };
  const planned = newChannelName(plan, key);
  if (planned != null) return { channel: 0, defaultName: planned };
  return { channel: keptChannels(plan)[key] ?? ch, defaultName };
};

interface TimestampFieldsProps {
  path: deep.Path<ReadSource>;
  /** The index of the message in the source's reads. */
  read: number;
  /** The format of the message. Only a JSON message has timestamp fields. */
  encoding?: payload.Format;
  /** The fields of the message format. */
  fields: icd.JSONField[];
  /** The prefix of the names of the channels that deploying creates. */
  prefix: string;
  /** Names the time that the source stamps each sample with, such as "Arrival time". */
  sourceLabel: string;
  plan?: MessagePlan;
}

type TimingMode = "source" | "payload";

/** Picks where each sample of a message gets its time. */
const TimestampFields: FC<TimestampFieldsProps> = ({
  path,
  read,
  encoding = "json",
  fields,
  prefix,
  sourceLabel,
  plan,
}) => {
  const { get, set } = Form.useContext();
  const readPath = path.messages[read];
  const held = Form.useFieldValue(readPath.time, { optional: true });
  const bindings = Form.useFieldValue(readPath.bindings);
  const sourceDisabled = Form.useFieldValue(path.disabled);
  const timeBinding = bindings.find(({ field }) => field === held);
  // Deploying gives a time field no channel when the read binds another field.
  const showsChannel =
    timeBinding != null && (timeBinding.channel !== 0 || bindings.length === 1);
  const timestamps = fields.filter(({ type }) => type === "timestamp");
  const timeable = timestamps.filter(givesTime);
  const time = timestamps.find(({ key }) => key === held);
  // An edit of the ICD can give the time field another type.
  const lost =
    held != null && time == null ? fields.find(({ key }) => key === held) : undefined;
  const setTime = (next: string | undefined) =>
    set(readPath, withTime(get(readPath).value, next));
  const handleMode = (mode: TimingMode) =>
    setTime(mode === "payload" ? timeable.at(0)?.key : undefined);
  const invalid = time != null && !givesTime(time);
  return (
    <>
      <Input.Item
        label="Source"
        status={lost != null ? "error" : undefined}
        helpText={
          lost != null
            ? `The field ${lost.name} is no longer a timestamp, so it cannot be the time field.`
            : encoding !== "json"
              ? `A ${encoding} message has no timestamp field to read the time from.`
              : timestamps.length === 0
                ? "Give a field a timestamp type to read the time from the payload."
                : timeable.length === 0
                  ? "Remove the default of a timestamp field to read the time from the payload."
                  : undefined
        }
      >
        <Select.Buttons<TimingMode>
          value={held == null ? "source" : "payload"}
          onChange={handleMode}
        >
          <Select.Item<TimingMode> itemKey="source">{sourceLabel}</Select.Item>
          <Select.Item<TimingMode> itemKey="payload" disabled={timeable.length === 0}>
            Payload value
          </Select.Item>
        </Select.Buttons>
      </Input.Item>
      {time != null && (
        <Input.Item
          label="Field"
          padHelpText={false}
          helpText={
            invalid
              ? `${time.name} has a constant default, so it cannot be the time field. Remove its default in the message format.`
              : undefined
          }
          status={invalid ? "error" : undefined}
        >
          <Select.Simple<string>
            value={time.key}
            onChange={setTime}
            resourceName="field"
            allowNone={false}
          >
            {timestamps.map((field) => (
              <Select.Item<string>
                key={field.key}
                itemKey={field.key}
                label={field.name}
                textValue={field.name}
                disabled={!givesTime(field)}
              >
                <Icon.Time />
                {field.name}
                {!givesTime(field) && (
                  <Select.ItemDescription>
                    It has a constant default, so it cannot be the time field.
                  </Select.ItemDescription>
                )}
              </Select.Item>
            ))}
          </Select.Simple>
        </Input.Item>
      )}
      {showsChannel && (
        <Task.ChannelNameField
          {...previewOf(
            plan,
            timeBinding.field,
            timeBinding.channel,
            `${prefix}_${time == null ? "time" : channel.escapeInvalidName(time.name)}`,
          )}
          skipped={sourceDisabled}
        />
      )}
    </>
  );
};

export interface FieldDetailsProps {
  path: deep.Path<ReadSource>;
  /** Sections after the field, such as its last payload. */
  children?: ReactNode;
  /** The index of the message in the source's reads. */
  read: number;
  field: TreeField;
  format: FormatForm;
  /** The prefix of the names of the channels that deploying creates. */
  prefix: string;
  /** The scale of each input of the task that has one. */
  scales: scale.Key[];
  /** The task can tare its float channels. */
  tareable?: boolean;
}

interface FieldSectionProps {
  payload: deep.Path<icd.Message["payload"]>;
  field: icd.FieldKey;
  actions: ReactNode;
}

const FIELD_SECTIONS: Record<
  payload.Format,
  (props: FieldSectionProps) => ReactElement
> = {
  json: ({ payload, field, actions }) => (
    <JSONField
      path={deep.variant(payload, "format", "json").fields[field]}
      actions={actions}
    />
  ),
  text: ({ payload, field, actions }) => (
    <TextField
      path={deep.variant(payload, "format", "text").fields[field]}
      actions={actions}
    />
  ),
  binary: ({ payload, field, actions }) => (
    <BinaryField
      path={deep.variant(payload, "format", "binary").fields[field]}
      actions={actions}
    />
  ),
};

const STALE_CHANNEL_HELP =
  "This field no longer fits its channel. Deploy creates a new channel for it.";

const STALE_DATA_TYPE_HELP = "This field no longer fits this data type. Pick another.";

interface StaleChannelProps {
  channel: channel.Key;
  field: Field;
  /** The scale that the task reads the field through, if any. */
  through?: scale.Key;
}

/**
 * Warns when the channel can no longer hold the values of the field. Deploy fixes it,
 * so it is not an error.
 */
const StaleChannel = ({
  channel: key,
  field,
  through,
}: StaleChannelProps): ReactElement | null => {
  const { data } = Channel.useResultDataType({ key });
  if (data == null || converts(field, data.toString(), through)) return null;
  return <Text.Text status="warning">{STALE_CHANNEL_HELP}</Text.Text>;
};

/**
 * The format of a field, which each edit saves to the ICD at once, then the channel
 * that the task reads it into, and the scale that it goes through.
 */
export const FieldDetails: FC<FieldDetailsProps> = ({
  path,
  read,
  field,
  format,
  prefix,
  scales,
  tareable,
  children,
}) => {
  const readPath = path.messages[read];
  const plan = usePlan(path, read);
  const bindings = Form.useFieldValue(readPath.bindings);
  const message = Form.useFieldValue(readPath.message);
  const icdKey = Form.useFieldValue(path.icd);
  const sourceDisabled = Form.useFieldValue(path.disabled);
  const payloadPath = ICD.formPath.messages[message].payload;
  const messageFormat = Form.useFieldValue(payloadPath.format, { ctx: format });
  const formatted = Form.useFieldValue(fieldsPath(message)[field.key], {
    ctx: format,
  });
  const i = bindings.findIndex(({ field: key }) => key === field.key);
  const binding = i < 0 ? undefined : bindings[i];
  const scalable = takesScale(formatted);
  const through = scalable ? binding?.scale : undefined;
  const staleDataType =
    binding?.channel === 0 &&
    binding.dataType != null &&
    binding.dataType !== "" &&
    !converts(formatted, binding.dataType, through);
  const preview =
    binding == null
      ? undefined
      : previewOf(
          plan,
          field.key,
          binding.channel,
          `${prefix}_${channel.escapeInvalidName(field.name)}`,
        );
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <Form.Sections>
        <Form.Form<typeof ICD.formSchema> {...format}>
          {FIELD_SECTIONS[messageFormat]({
            payload: payloadPath,
            field: field.key,
            actions: (
              <OpenInEditor icdKey={icdKey} message={message} field={field.key} />
            ),
          })}
        </Form.Form>
        {children}
        <Form.Section title="Channel">
          {preview == null ? (
            <Text.Text status="disabled">
              The task does not read this field. Click its dot to read it.
            </Text.Text>
          ) : (
            <>
              <Task.ChannelNameField {...preview} skipped={sourceDisabled} />
              <Task.Payload.DataTypeField
                path={readPath.bindings[i].dataType}
                channel={preview.channel}
                defaultDataType={defaultDataType(formatted, through)}
                hideDataTypes={hiddenDataTypes(formatted, through)}
              />
              {binding != null && binding.channel !== 0 && (
                <StaleChannel
                  channel={binding.channel}
                  field={formatted}
                  through={through}
                />
              )}
              {staleDataType && (
                <Text.Text status="error">{STALE_DATA_TYPE_HELP}</Text.Text>
              )}
            </>
          )}
        </Form.Section>
        {scalable && binding != null && preview != null && (
          <Scale.Section
            path={readPath.bindings[i].scale}
            rawPath={readPath.bindings[i].raw}
            channel={binding.channel}
            defaultName={preview.defaultName}
            unit={formatted.units}
            scales={scales}
            tareable={tareable}
            skipped={sourceDisabled}
          />
        )}
      </Form.Sections>
    </Flex.Box>
  );
};

export interface MessageSectionsProps extends Omit<
  TimestampFieldsProps,
  "encoding" | "fields" | "plan"
> {
  format: FormatForm;
}

export interface MessageErrorProps {
  /** The message in the ICD, or null when the ICD has no message with its key. */
  message: icd.Message | null;
  /** A write task sends the message, so a binary identifier field is not a field. */
  written?: boolean;
}

interface Problem {
  message: string;
  description: string;
}

const MISSING: Problem = {
  message: "Message not found",
  description:
    "The ICD no longer has this message. Pick another message format, or remove it from the task.",
};

const NO_FIELDS: Problem = {
  message: "Message has no fields",
  description:
    "A task cannot deploy a message with no fields. Add a field to the message.",
};

const ONLY_IDENTIFIER: Problem = {
  message: "Message has only its identifier field",
  description:
    "A write task sets the identifier field itself. Add another field to the message.",
};

const NO_IDENTIFIER: Record<icd.IdentifierType, Problem> = {
  can: {
    message: "Message has no CAN identifier",
    description:
      "A CAN task tells frames apart by their CAN ID. Set the identifier of the message to CAN.",
  },
  field: {
    message: "Message has no field identifier",
    description:
      "The task tells frames apart by a field value. Set the identifier of the message to a field value.",
  },
};

const IdentifierContext = createContext<icd.IdentifierType | undefined>(undefined);
IdentifierContext.displayName = "ICD.IdentifierContext";

export interface RequireIdentifierProps extends PropsWithChildren {
  /** The type of identifier that each message needs. None when undefined. */
  type?: icd.IdentifierType;
}

/** Marks each message in children with no identifier of type, as a task needs one. */
export const RequireIdentifier = ({
  type,
  children,
}: RequireIdentifierProps): ReactElement => (
  <IdentifierContext value={type}>{children}</IdentifierContext>
);

/** @returns the type of identifier that an enclosing RequireIdentifier needs. */
export const useRequiredIdentifier = (): icd.IdentifierType | undefined =>
  useContext(IdentifierContext);

interface ProblemArgs extends MessageErrorProps {
  /** The type of identifier that the message needs. */
  identifier?: icd.IdentifierType;
}

/** @returns what is wrong with the message, or null when nothing is. */
const problemOf = ({
  message,
  written = false,
  identifier,
}: ProblemArgs): Problem | null => {
  if (message == null) return MISSING;
  if (message.payload.fields.length === 0) return NO_FIELDS;
  if (written && writeFields(message).length === 0) return ONLY_IDENTIFIER;
  if (identifier == null) return null;
  const { payload } = message;
  const has = payload.format === "binary" && payload.identifier?.type === identifier;
  return has ? null : NO_IDENTIFIER[identifier];
};

const errorOf = (props: ProblemArgs): ReactElement | null => {
  const problem = problemOf(props);
  return problem == null ? null : (
    <Status.Summary variant="error" {...problem} center={false} />
  );
};

/**
 * Shows an error when the ICD has no such message, when it has no fields that the task
 * fills, or when it has no identifier that an enclosing RequireIdentifier needs, as the
 * task cannot deploy it. Place it in the section that holds the message.
 */
export const MessageError = (props: MessageErrorProps): ReactElement | null => {
  const identifier = useContext(IdentifierContext);
  return errorOf({ ...props, identifier });
};

export interface MessageMarkProps {
  icdKey: icd.Key;
  /** The messages of the item. The mark shows the problem of the first bad one. */
  messages: icd.MessageKey[];
  /** A write task sends the messages, so a binary identifier field is not a field. */
  written?: boolean;
}

/**
 * Marks a tree item with an error for the problems that {@link MessageError} shows. Its
 * tooltip says which.
 */
export const MessageMark = ({
  icdKey,
  messages,
  written = false,
}: MessageMarkProps): ReactElement | null => {
  const identifier = useContext(IdentifierContext);
  const held = Form.useFieldValue(ICD.formPath.messages, {
    optional: true,
    ctx: useFormats().get(icdKey),
  });
  const problem =
    messages
      .map((key) =>
        problemOf({
          message: held?.find((m) => m.key === key) ?? null,
          written,
          identifier,
        }),
      )
      .find((p) => p != null) ?? null;
  return problem == null ? null : <Task.Views.TreeError {...problem} />;
};

/** Shows the error of {@link MessageError} in a section of its own. */
const MessageStatus = (props: MessageErrorProps): ReactElement | null => {
  const identifier = useContext(IdentifierContext);
  const error = errorOf({ ...props, identifier });
  return error == null ? null : <Form.Section title="Message">{error}</Form.Section>;
};

interface FrameProps {
  path: deep.Path<icd.Message["payload"]>;
  format: payload.Format;
}

const Frame = ({ path, format }: FrameProps): ReactElement | null => {
  switch (format) {
    case "json":
      return null;
    case "text": {
      const text = deep.variant(path, "format", "text");
      return (
        <Form.Section title="Frame">
          <Form.TextField path={text.prefix} label="Prefix" padHelpText={false} />
          <Form.TextField path={text.delimiter} label="Delimiter" padHelpText={false} />
        </Form.Section>
      );
    }
    case "binary": {
      const binary = deep.variant(path, "format", "binary");
      return (
        <Form.Section title="Frame">
          <Identifier path={binary} />
          <IdentifierFields path={binary} />
          <FormattedField<number>
            path={binary.length}
            label="Length"
            placeholder="Variable"
            unit="bytes"
            optional
            format={String}
            parse={(text) =>
              orError(parseUnsigned(text), "Length must be a whole number of bytes")
            }
          />
        </Form.Section>
      );
    }
  }
};

export interface MessageFrameProps {
  /** The open form of the ICD of message. */
  format: FormatForm;
  message: icd.Message;
}

/**
 * How message frames on the stream, edited in its ICD: the prefix and delimiter of a
 * text message, or the identifier and length of a binary message.
 */
export const MessageFrame = ({ format, message }: MessageFrameProps): ReactElement => (
  <Form.Form<typeof ICD.formSchema> {...format}>
    <Frame
      path={ICD.formPath.messages[message.key].payload}
      format={message.payload.format}
    />
  </Form.Form>
);

/** The problems, frame, timestamp, and fields of a message that a source reads. */
export const MessageSections: FC<MessageSectionsProps> = ({ format, ...rest }) => {
  const { path, read } = rest;
  const plan = usePlan(path, read);
  const readMessage = Form.useFieldValue(path.messages[read]);
  const message = Form.useFieldValue(ICD.formPath.messages[readMessage.message], {
    optional: true,
    ctx: format,
  });
  const fields = jsonFields(message);
  return (
    <>
      <MessageStatus message={message} />
      {message != null && <MessageFrame format={format} message={message} />}
      <Form.Section title="Timestamp">
        <TimestampFields
          {...rest}
          encoding={message?.payload.format}
          fields={fields}
          plan={plan}
        />
      </Form.Section>
      <Form.Form<typeof ICD.formSchema> {...format}>
        <FieldsStatus path={fieldsPath(readMessage.message)} />
      </Form.Form>
    </>
  );
};

export interface MessageDetailsProps extends MessageSectionsProps {
  /** Titles the section that matches the values of the message, such as "Documents". */
  matchTitle: string;
  /** Names the match option that takes every payload, such as "Any document". */
  anyLabel: string;
  onAddField: () => void;
  addFieldDisabled?: boolean;
}

/** The name and match of a message of a source that reads several, then the rest. */
export const MessageDetails: FC<MessageDetailsProps> = ({
  matchTitle,
  anyLabel,
  onAddField,
  addFieldDisabled = false,
  ...rest
}) => {
  const { path, read, format } = rest;
  const icdKey = Form.useFieldValue(path.icd);
  const key = Form.useFieldValue(path.messages[read].message);
  const encoding = Form.useFieldValue(ICD.formPath.messages[key].payload.format, {
    optional: true,
    ctx: format,
  });
  return (
    <Flex.Box y grow empty className={CSS.BE("details", "form")}>
      <Form.Sections>
        {encoding != null && (
          <Form.Form<typeof ICD.formSchema> {...format}>
            <Form.Section
              title="Message"
              actions={
                <>
                  <AddField onClick={onAddField} disabled={addFieldDisabled} />
                  <OpenInEditor icdKey={icdKey} message={key} />
                </>
              }
            >
              <Form.TextField
                path={ICD.formPath.messages[key].name}
                label="Name"
                padHelpText={false}
              />
            </Form.Section>
            {encoding === "json" && (
              <Form.Section title={matchTitle}>
                <Match
                  path={deep.variant(
                    ICD.formPath.messages[key].payload,
                    "format",
                    "json",
                  )}
                  anyLabel={anyLabel}
                />
              </Form.Section>
            )}
          </Form.Form>
        )}
        <MessageSections {...rest} />
      </Form.Sections>
    </Flex.Box>
  );
};
