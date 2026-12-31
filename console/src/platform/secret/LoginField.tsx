// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/secret/LoginField.css";

import type { rack, secret } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { deep } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Field, Select } from "@/platform/secret/Field";

export interface LoginRowProps extends PropsWithChildren {
  /** The path to the username in the form values. */
  username: deep.Path<string>;
}

/** A username beside the field of its password, equally wide on one line. */
export const LoginRow = ({ username, children }: LoginRowProps): ReactElement => (
  <Form.Field<string> path={username} label="Username" padHelpText={false} emptiable>
    {({ value, onChange }) => (
      <div className={CSS.B("login-field")}>
        <Input.Text value={value} onChange={onChange} />
        {children}
      </div>
    )}
  </Form.Field>
);

interface BaseProps {
  /** The path to the username in the form values. */
  username: deep.Path<string>;
  /** The name of the device. A created secret's name starts with it. */
  name: string;
  /** The rack of the device. The password lists only the file items of this rack. */
  rack: rack.Key;
}

export interface LoginFieldProps extends BaseProps {
  /** The path to the secret that holds the password in the form values. */
  password: deep.Path<secret.Key>;
  /** Whether the user may clear the password, which then holds the zero key. */
  allowNone?: boolean;
}

/** A username and the secret that holds its password, equally wide on one line. */
export const LoginField = ({
  username,
  password,
  name,
  rack,
  allowNone = false,
}: LoginFieldProps): ReactElement => (
  <LoginRow username={username}>
    <Field
      path={password}
      label="Password"
      defaultName={`${name} password`}
      rack={rack}
      padHelpText={false}
      required={!allowNone}
      allowNone={allowNone}
    />
  </LoginRow>
);

export interface OptionalPasswordLoginFieldProps extends BaseProps {
  /** The path to the optional secret that holds the password in the form values. */
  password: deep.Path<secret.Key | undefined>;
}

/**
 * A {@link LoginField} for form values that leave out a password the login does not
 * have. A cleared password is removed.
 */
export const OptionalPasswordLoginField = ({
  username,
  password,
  name,
  rack,
}: OptionalPasswordLoginFieldProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const value = Form.useFieldValue(password, { optional: true }) ?? "";
  const handleChange = (next: secret.Key) =>
    next === "" ? remove(password) : set(password, next);
  return (
    <LoginRow username={username}>
      <Input.Item label="Password" padHelpText={false}>
        <Select
          value={value}
          onChange={handleChange}
          defaultName={`${name} password`}
          rack={rack}
          allowNone
        />
      </Input.Item>
    </LoginRow>
  );
};
