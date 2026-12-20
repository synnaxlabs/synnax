// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/Identifier.css";

import type { icd } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { deep, payload, record } from "@synnaxlabs/x";
import { type ReactElement, useId } from "react";

import { CSS } from "@/platform/css";
import {
  formatHex,
  FormattedField,
  type Parsed,
  parseUnsigned,
} from "@/platform/icd/FormattedField";

type Type = icd.IdentifierType | "none";

const NAMES: Record<Type, string> = {
  none: "None",
  can: "CAN",
  field: "Field value",
};

const TYPES = record.keys(NAMES);

const create = (
  type: icd.IdentifierType,
  fields: icd.BinaryField[],
): icd.Identifier => {
  switch (type) {
    case "can":
      return {
        type,
        id: 0,
        extended: false,
        fd: false,
        bitrateSwitched: false,
        transport: { type: "frame" },
      };
    case "field": {
      const [first] = fields;
      const value: icd.RawValue = {
        type: first?.kind === "integer" ? "integer" : "unsigned",
        value: "0",
      };
      return { type, field: first?.key ?? "", value };
    }
  }
};

const MAX_ID = 0x1fffffff;
const MAX_MASK = 0xffffffff;

/**
 * Parses a CAN ID up to the largest extended one. The Core checks an ID against the
 * smaller bound of a standard frame.
 */
export const parseCANID = (text: string): Parsed<number> => {
  const id = parseUnsigned(text);
  if (id == null) return { error: "ID must be a hex number, such as 0x1F0" };
  if (id > MAX_ID) return { error: `A CAN ID is at most ${formatHex(MAX_ID)}` };
  return { value: id };
};

const parseMask = (text: string): Parsed<number> => {
  const mask = parseUnsigned(text);
  if (mask == null) return { error: "Mask must be a hex number, such as 0x7F0" };
  if (mask > MAX_MASK) return { error: `Mask is at most ${formatHex(MAX_MASK)}` };
  return { value: mask };
};

/**
 * @returns the raw value that text spells. A signed field takes a signed integer and an
 * unsigned field an unsigned one, when the number allows it.
 */
const parseValue = (text: string, signed: boolean): Parsed<icd.RawValue> => {
  const value = text.trim();
  const integer = payload.integerZ.safeParse(value);
  const unsigned = payload.unsignedZ.safeParse(value);
  if (integer.success && (signed || !unsigned.success))
    return { value: { type: "integer", value: integer.data } };
  if (unsigned.success) return { value: { type: "unsigned", value: unsigned.data } };
  return { error: "Value must be a whole number that fits 64 bits" };
};

interface FlagProps extends Pick<Form.UseFieldOptions<boolean>, "onChange"> {
  path: deep.Target<boolean>;
  label: string;
  disabled?: boolean;
}

const Flag = ({ path, label, disabled, onChange }: FlagProps): ReactElement => {
  const id = useId();
  const labelID = `${id}-label`;
  const field = Form.useField(path, { onChange });
  return (
    <Flex.Box x align="center" gap="small">
      <Input.Checkbox
        id={id}
        aria-labelledby={labelID}
        value={field.value}
        onChange={field.onChange}
        preview={field.preview}
        disabled={disabled}
      />
      <Text.Text
        el="label"
        id={labelID}
        htmlFor={id}
        color={disabled === true ? 8 : undefined}
      >
        {label}
      </Text.Text>
    </Flex.Box>
  );
};

interface CANFieldsProps {
  path: deep.Path<icd.CANIdentifier>;
}

const TRANSPORT_NAMES: Record<icd.TransportType, string> = {
  frame: "Single frame",
  j1939: "J1939",
  fast_packet: "NMEA 2000 fast packet",
};

/**
 * @returns id with transport. J1939 and NMEA 2000 send only classic frames with an
 * extended ID.
 */
const withTransport = (
  id: icd.CANIdentifier,
  transport: icd.TransportType,
): icd.CANIdentifier =>
  transport === "frame"
    ? { ...id, transport: { type: transport } }
    : {
        ...id,
        extended: true,
        fd: false,
        bitrateSwitched: false,
        transport: { type: transport },
      };

const Transport = ({ path }: CANFieldsProps): ReactElement => {
  const { get, set, mode } = Form.useContext();
  const { type } = Form.useFieldValue(path.transport);
  return (
    <Input.Item label="Transport" padHelpText>
      <Select.Buttons<icd.TransportType>
        value={type}
        onChange={(next: icd.TransportType) =>
          set(path, withTransport(get(path).value, next))
        }
        preview={mode === "preview"}
      >
        {record.entries(TRANSPORT_NAMES).map(([key, name]) => (
          <Select.Item<icd.TransportType> key={key} itemKey={key}>
            {name}
          </Select.Item>
        ))}
      </Select.Buttons>
    </Input.Item>
  );
};

const CANFields = ({ path }: CANFieldsProps): ReactElement => {
  const { extended, fd, transport } = Form.useFieldValue(path);
  // A flag that breaks a rule of the transport stays enabled, so a person can fix it.
  const single = transport.type === "frame";
  const states = [
    Form.useFieldState(path.extended),
    Form.useFieldState(path.fd),
    Form.useFieldState(path.bitrateSwitched),
  ];
  const error = states.find((s) => s?.status.variant === "error")?.status;
  return (
    <>
      <Flex.Box x>
        <FormattedField<number>
          path={path.id}
          label="ID"
          format={formatHex}
          parse={parseCANID}
        />
        <FormattedField<number>
          path={path.mask}
          label="Mask"
          placeholder="Exact match"
          optional
          format={formatHex}
          parse={parseMask}
        />
      </Flex.Box>
      <Transport path={path} />
      <Input.Item
        label="Frame type"
        padHelpText
        helpText={error?.message}
        status={error?.variant}
      >
        <Flex.Box x wrap align="center" className={CSS.BE("icd-identifier", "flags")}>
          <Flag
            path={path.extended}
            label="Extended ID"
            disabled={!single && extended}
          />
          <Flag
            path={path.fd}
            label="CAN FD"
            disabled={!single && !fd}
            onChange={(next, { set }) => {
              if (!next) set(path.bitrateSwitched, false);
            }}
          />
          <Flag path={path.bitrateSwitched} label="Bitrate switch" disabled={!fd} />
        </Flex.Box>
      </Input.Item>
    </>
  );
};

interface FieldFieldsProps {
  path: deep.Path<icd.FieldIdentifier>;
  fields: icd.BinaryField[];
}

const FieldFields = ({ path, fields }: FieldFieldsProps): ReactElement => {
  const key = Form.useFieldValue(path.field);
  const signed = fields.find((f) => f.key === key)?.kind === "integer";
  return (
    <Flex.Box x>
      <Form.Field path={path.field} label="Field">
        {(p) => (
          <Select.Simple<string> resourceName="field" variant="floating" {...p}>
            {fields.map(({ key, name }) => (
              <Select.Item key={key} itemKey={key}>
                {name}
              </Select.Item>
            ))}
          </Select.Simple>
        )}
      </Form.Field>
      <FormattedField<icd.RawValue>
        path={path.value}
        label="Value"
        format={({ value }) => value}
        parse={(text) => parseValue(text, signed)}
      />
    </Flex.Box>
  );
};

interface TypeFieldsProps {
  path: deep.Target<icd.Identifier | undefined>;
  type: icd.IdentifierType;
  fields: icd.BinaryField[];
}

const TypeFields = ({ path, type, fields }: TypeFieldsProps): ReactElement => {
  switch (type) {
    case "can":
      return <CANFields path={deep.variant(path, "type", "can")} />;
    case "field":
      return <FieldFields path={deep.variant(path, "type", "field")} fields={fields} />;
  }
};

export interface IdentifierProps {
  /** The form path of the binary payload. */
  path: deep.Path<icd.BinaryPayload>;
}

/** Picks how a binary message selects the frames that belong to it. */
export const Identifier = ({ path }: IdentifierProps): ReactElement => {
  const { set, mode } = Form.useContext();
  const type = Form.useFieldValue(deep.present(path.identifier).type, {
    optional: true,
  });
  const fields = Form.useFieldValue(path.fields);
  const handleChange = (next: Type) =>
    set(path.identifier, next === "none" ? undefined : create(next, fields));
  // A field identifier must name a field, so it needs one to pick.
  const types = TYPES.filter((t) => t !== "field" || fields.length > 0 || t === type);
  return (
    <Input.Item label="Identifier" padHelpText>
      <Select.Simple<Type>
        resourceName="identifier"
        value={type ?? "none"}
        onChange={handleChange}
        variant="floating"
        preview={mode === "preview"}
      >
        {types.map((t) => (
          <Select.Item key={t} itemKey={t}>
            {NAMES[t]}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

/** Edits the values the message's identifier matches frames against. */
export const IdentifierFields = ({ path }: IdentifierProps): ReactElement | null => {
  const identifier = Form.useFieldValue(path.identifier, { optional: true });
  const fields = Form.useFieldValue(path.fields);
  if (identifier == null) return null;
  return <TypeFields path={path.identifier} type={identifier.type} fields={fields} />;
};
