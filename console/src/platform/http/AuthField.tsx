// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/http/AuthField.css";

import type { http, rack } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { Secret } from "@/platform/secret";

/** The auth choices the field shows. An API key is one choice sent two ways. */
type AuthKind = "none" | "bearer" | "api_key" | "basic";

type SendAs = "header" | "query_param";

const kindOf = (type: http.auth.AuthType): AuthKind =>
  type === "api_key_header" || type === "api_key_query_param" ? "api_key" : type;

const ZERO_AUTHS: Record<AuthKind, http.auth.Auth> = {
  none: { type: "none" },
  bearer: { type: "bearer", token: "" },
  api_key: { type: "api_key_header", key: "", header: "" },
  basic: { type: "basic", username: "" },
};

export interface AuthFieldProps {
  /** The path to the login in the form values. */
  path: deep.Path<http.auth.Auth>;
  /** The rack of the device. The secret fields list only this rack's files. */
  rack: rack.Key;
  /** The name of the device. A created secret's name starts with it. */
  name: string;
}

/**
 * The fields of an HTTP login: its type, and the token, API key, or username and
 * password that the type sends. A basic login may have no password.
 */
export const AuthField = ({ path, rack, name }: AuthFieldProps): ReactElement => {
  const { get, set } = Form.useContext();
  const authType = Form.useFieldValue(path.type);
  const bearer = deep.variant(path, "type", "bearer");
  const basic = deep.variant(path, "type", "basic");
  const header = deep.variant(path, "type", "api_key_header");
  const query = deep.variant(path, "type", "api_key_query_param");
  const secretField = (role: string) => ({
    defaultName: `${name} ${role}`,
    rack,
    padHelpText: false,
    allowNone: false,
  });

  // A new send-as keeps the key, since both API key variants hold one.
  const handleSendAs = (sendAs: SendAs) => {
    const auth = get(path).value;
    const key = "key" in auth ? auth.key : "";
    set(
      path,
      sendAs === "header"
        ? { type: "api_key_header", key, header: "" }
        : { type: "api_key_query_param", key, parameter: "" },
    );
  };

  return (
    <>
      <Form.Field path={path.type} label="Type" padHelpText={false}>
        {({ value }) => (
          <SelectAuthKind
            value={kindOf(value)}
            onChange={(kind: AuthKind) => set(path, ZERO_AUTHS[kind])}
          />
        )}
      </Form.Field>
      {authType === "bearer" && (
        <Secret.Field path={bearer.token} label="Token" {...secretField("token")} />
      )}
      {authType === "basic" && (
        <Form.Field<string>
          path={basic.username}
          label="Username"
          padHelpText={false}
          emptiable
        >
          {({ value, onChange }) => (
            <LoginField
              value={value}
              onChange={onChange}
              path={basic}
              rack={rack}
              name={name}
            />
          )}
        </Form.Field>
      )}
      {kindOf(authType) === "api_key" && (
        <>
          <Input.Item label="Key location" padHelpText={false}>
            <SelectSendAs
              value={authType === "api_key_header" ? "header" : "query_param"}
              onChange={handleSendAs}
            />
          </Input.Item>
          {authType === "api_key_header" ? (
            <Form.TextField path={header.header} label="Header" padHelpText={false} />
          ) : (
            <Form.TextField
              path={query.parameter}
              label="Parameter"
              padHelpText={false}
            />
          )}
          <Secret.Field
            path={authType === "api_key_header" ? header.key : query.key}
            label="Key"
            {...secretField("API key")}
          />
        </>
      )}
    </>
  );
};

interface LoginFieldProps extends Input.Control<string> {
  /** The path to the basic login in the form values. */
  path: deep.Path<http.auth.BasicAuth>;
  rack: rack.Key;
  name: string;
}

/**
 * The basic auth username and password, equally wide on one line. A cleared password
 * leaves the login with no password.
 */
const LoginField = ({
  value,
  onChange,
  path,
  rack,
  name,
}: LoginFieldProps): ReactElement => {
  const { get, set } = Form.useContext();
  const password = Form.useFieldValue(path.password, { optional: true });
  const handlePassword = (next: string) => {
    const { username } = get(path).value;
    set(
      path,
      next === ""
        ? { type: "basic", username }
        : { type: "basic", username, password: next },
    );
  };
  return (
    <div className={CSS.BE("http-auth", "login")}>
      <Input.Text value={value} onChange={onChange} />
      <Input.Item label="Password" padHelpText={false}>
        <Secret.Select
          value={password ?? ""}
          onChange={handlePassword}
          defaultName={`${name} password`}
          rack={rack}
          allowNone
        />
      </Input.Item>
    </div>
  );
};

const SelectAuthKind = (props: Select.ButtonsProps<AuthKind>) => (
  <Select.Buttons<AuthKind> {...props}>
    <Select.Item<AuthKind> itemKey="none">None</Select.Item>
    <Select.Item<AuthKind> itemKey="bearer">Bearer token</Select.Item>
    <Select.Item<AuthKind> itemKey="api_key">API key</Select.Item>
    <Select.Item<AuthKind> itemKey="basic">Basic</Select.Item>
  </Select.Buttons>
);

const SelectSendAs = (props: Select.ButtonsProps<SendAs>) => (
  <Select.Buttons<SendAs> {...props}>
    <Select.Item<SendAs> itemKey="header">Header</Select.Item>
    <Select.Item<SendAs> itemKey="query_param">Query parameter</Select.Item>
  </Select.Buttons>
);
