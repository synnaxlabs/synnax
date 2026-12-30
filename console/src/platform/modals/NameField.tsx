// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { ReactElement } from "react";

export interface NameFieldProps extends Form.TextFieldProps {}

/** The first field of a dialog that creates, connects, or configures a named object. */
export const NameField = ({
  label = "Name",
  inputProps,
  ...rest
}: NameFieldProps): ReactElement | null => (
  <Form.TextField
    label={label}
    inputProps={{ autoFocus: true, ...inputProps }}
    {...rest}
  />
);

export interface NameInputProps extends Input.TextProps {
  /** Defaults to "Name". */
  label?: string;
  /** Marks the field. Defaults to true. */
  required?: boolean;
  helpText?: string;
  /** Shows under the field, in place of the help text. */
  error?: string;
}

/** A {@link NameField} for a dialog that has no form. */
export const NameInput = ({
  label = "Name",
  required = true,
  helpText,
  error,
  ...rest
}: NameInputProps): ReactElement => (
  <Input.Item
    label={label}
    required={required}
    helpText={error ?? helpText}
    status={error != null ? "error" : "success"}
    padHelpText
  >
    <Input.Text autoFocus aria-required={required} {...rest} />
  </Input.Item>
);
