// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { deep, strings } from "@synnaxlabs/x";
import type { ReactElement } from "react";

export interface NumericProps extends Pick<
  Form.NumericFieldProps,
  "path" | "className" | "inputProps" | "helpText"
> {
  label: string;
}

/**
 * @returns the message without the name of its field, which the label above it shows:
 * "Must be at least 0" for "Stream rate must be greater than or equal to 0". A refusal
 * from a deploy has no name to leave out.
 */
const shorten = (message: string, names: string[]): string => {
  const name = names.find((n) => message.startsWith(`${n} `));
  const rule = name == null ? message : message.slice(name.length + 1);
  if (!rule.startsWith("must ")) return message;
  return strings
    .capitalize(rule)
    .replace("greater than or equal to", "at least")
    .replace("less than or equal to", "at most");
};

/**
 * A number in the header row of a task form. Its border shows an error or a warning,
 * and the whole message wraps under it.
 */
export const Numeric = ({
  label,
  path: target,
  className,
  inputProps,
  helpText,
}: NumericProps): ReactElement => {
  const path = target as deep.Target<number>;
  const field = Form.useField(path);
  const { variant, message } = field.status;
  Form.useStatusDisplay(path);
  const names = [label, strings.toSentence(deep.element(String(path), -1))];
  return (
    <Input.Item
      label={label}
      className={className}
      status={variant}
      helpText={message === "" ? helpText : shorten(message, names)}
      padHelpText
    >
      <Input.Numeric
        value={field.value}
        onChange={field.onChange}
        preview={field.preview}
        status={status.keepVariants(variant, ["error", "warning"])}
        {...inputProps}
      />
    </Input.Item>
  );
};
