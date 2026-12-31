// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/icd/FormattedField.css";

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import type { deep } from "@synnaxlabs/x";
import { type ReactElement, useId, useState } from "react";

import { CSS } from "@/platform/css";

/** What the text of a field holds: a value, or a sentence on why it holds none. */
export type Parsed<V> = { value: V } | { error: string };

/** @returns value as parsed, or error when value is null. */
export const orError = <V,>(value: V | null, error: string): Parsed<V> =>
  value == null ? { error } : { value };

interface Refused {
  text: string;
  error: string;
}

export interface FormattedInputProps<V> {
  label: string;
  /** Whether the label shows above the input. A hidden label names the input. */
  showLabel?: boolean;
  /** Whether the space of the error shows while there is none. */
  padHelpText?: boolean;
  /** The value, or undefined for none. */
  value?: V;
  /** Called with a value that the text parses to, or undefined when it is cleared. */
  onChange: (value: V | undefined) => void;
  /** Shown while the text is empty. */
  placeholder?: string;
  /** Shown after the text, such as "ms". */
  unit?: string;
  /** Whether clearing the text clears the value. */
  optional?: boolean;
  /** The status of the value, shown while the text parses. */
  status?: Status.Crude;
  preview?: boolean;
  className?: string;
  format: (value: V) => string;
  parse: (text: string) => Parsed<V>;
}

/**
 * A text input for a value the user writes in a format, such as a hexadecimal ID. The
 * text commits on blur or Enter. Text that does not parse stays in the input, with its
 * error under it, until the next edit, and the value stays as it was.
 */
export const FormattedInput = <V,>({
  label,
  showLabel = true,
  padHelpText = true,
  value,
  onChange,
  placeholder,
  unit,
  optional = false,
  status,
  preview = false,
  className,
  format,
  parse,
}: FormattedInputProps<V>): ReactElement => {
  const [refused, setRefused] = useState<Refused | null>(null);
  const handleChange = (text: string) => {
    setRefused(null);
    if (optional && text.trim() === "") return onChange(undefined);
    const parsed = parse(text);
    if ("error" in parsed) setRefused({ text, error: parsed.error });
    else onChange(parsed.value);
  };
  const variant = refused == null ? status?.variant : "error";
  const error = refused?.error ?? status?.message;
  const errorID = useId();
  return (
    <Input.Item
      label={label}
      showLabel={showLabel}
      status={variant}
      className={className}
    >
      <Input.Text
        aria-label={showLabel ? undefined : label}
        value={refused?.text ?? (value == null ? "" : format(value))}
        onChange={handleChange}
        onKeyDown={(e) => {
          if (e.key === "Escape") setRefused(null);
        }}
        placeholder={placeholder}
        endContent={unit}
        onlyChangeOnBlur
        preview={preview}
        status={Status.removeVariants(variant, "success")}
        aria-describedby={error ? errorID : undefined}
      />
      {(padHelpText || error) && (
        <Input.HelpText
          id={errorID}
          variant={variant}
          className={CSS.BE("icd-formatted-field", "error")}
        >
          {error}
        </Input.HelpText>
      )}
    </Input.Item>
  );
};

export interface FormattedFieldProps<V> extends Omit<
  FormattedInputProps<V>,
  "value" | "onChange" | "status" | "preview"
> {
  path: deep.Target<V | undefined>;
  /** Called in place of removing the value when an optional field is cleared. */
  onClear?: () => void;
}

/** A {@link FormattedInput} for the value at path of the enclosing form. */
export const FormattedField = <V,>({
  path,
  optional = false,
  onClear,
  ...rest
}: FormattedFieldProps<V>): ReactElement => {
  const { set, mode } = Form.useContext();
  const state = Form.useFieldState(path, { optional });
  return (
    <FormattedInput<V>
      {...rest}
      optional={optional}
      value={state?.value}
      status={state?.status}
      preview={mode === "preview"}
      onChange={(value) => {
        if (value != null) return set(path, value);
        if (onClear == null) set(path, undefined);
        else onClear();
      }}
    />
  );
};

/**
 * Parses a whole number of 0 or more, written in decimal or, with a 0x prefix, in
 * hexadecimal.
 */
export const parseUnsigned = (text: string): number | null => {
  const trimmed = text.trim();
  if (trimmed === "") return null;
  const value = Number(trimmed);
  return Number.isInteger(value) && value >= 0 ? value : null;
};

/** Formats an integer in hexadecimal with a 0x prefix. */
export const formatHex = (value: number): string =>
  `0x${value.toString(16).toUpperCase()}`;

/** Formats bytes as pairs of uppercase hexadecimal digits split by spaces. */
export const formatHexBytes = (bytes: Uint8Array): string =>
  Array.from(bytes, (b) => b.toString(16).toUpperCase().padStart(2, "0")).join(" ");

/**
 * Parses bytes written as pairs of hexadecimal digits. Spaces and 0x prefixes are
 * optional.
 * @returns null when the text holds no bytes or a digit is missing.
 */
export const parseHexBytes = (text: string): Uint8Array | null => {
  const digits = text.replace(/0x/gi, "").replace(/\s/g, "");
  if (digits.length === 0 || digits.length % 2 !== 0 || /[^0-9a-f]/i.test(digits))
    return null;
  return Uint8Array.from(digits.match(/../g) ?? [], (pair) => parseInt(pair, 16));
};

const ESCAPES: Record<string, string> = { "\\": "\\", n: "\n", r: "\r", t: "\t" };

const ESCAPED = Object.fromEntries(
  Object.entries(ESCAPES).map(([code, char]) => [char, `\\${code}`]),
);

/**
 * Formats text so that each control character shows: a backslash becomes \\, a new
 * line \n, a carriage return \r, a tab \t, and any other control character \xNN.
 */
export const formatEscaped = (text: string): string =>
  Array.from(text, (char) => {
    if (char in ESCAPED) return ESCAPED[char];
    const code = char.charCodeAt(0);
    if (code < 0x20 || code === 0x7f)
      return `\\x${code.toString(16).toUpperCase().padStart(2, "0")}`;
    return char;
  }).join("");

/**
 * Parses text written with the escapes of {@link formatEscaped}. \xNN takes an ASCII
 * code, from 00 to 7F.
 * @returns null when the text is empty or holds an escape it does not know.
 */
export const parseEscaped = (text: string): string | null => {
  let out = "";
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== "\\") {
      out += text[i];
      continue;
    }
    const code = text[i + 1];
    if (code in ESCAPES) {
      out += ESCAPES[code];
      i++;
      continue;
    }
    const hex = text.slice(i + 2, i + 4);
    if (code !== "x" || !/^[0-7][0-9a-f]$/i.test(hex)) return null;
    out += String.fromCharCode(parseInt(hex, 16));
    i += 3;
  }
  return out.length === 0 ? null : out;
};
