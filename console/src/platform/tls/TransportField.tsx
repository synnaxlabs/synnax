// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Field } from "@/platform/tls/Field";

const ITEMS = (
  <>
    <Select.Item itemKey="plaintext">Plaintext</Select.Item>
    <Select.Item itemKey="tls">TLS</Select.Item>
  </>
);

export interface TransportFieldProps {
  /** The path to the transport in the form values. */
  path: deep.Path<tls.Transport>;
  /** The rack of the device. The certificate fields list only this rack's files. */
  rack: rack.Key;
  /** The name of the device. A created certificate's name starts with it. */
  name: string;
  /** The items of the transport select. Plaintext, then TLS, when absent. */
  items?: ReactElement;
}

/** Selects plaintext or TLS, and shows the fields of a TLS connection. */
export const TransportField = ({
  path,
  rack,
  name,
  items = ITEMS,
}: TransportFieldProps): ReactElement => {
  const { set } = Form.useContext();
  const transport = Form.useFieldValue(path);
  const handleType = (type: tls.TransportType) =>
    set(
      path,
      type === "tls" ? { type, serverTrust: { type: "system_roots" } } : { type },
    );
  return (
    <>
      <Input.Item label="Transport" padHelpText={false}>
        <Select.Simple<tls.TransportType>
          value={transport.type}
          onChange={handleType}
          resourceName="transport"
        >
          {items}
        </Select.Simple>
      </Input.Item>
      {transport.type === "tls" && (
        <Field path={deep.variant(path, "type", "tls")} rack={rack} name={name} />
      )}
    </>
  );
};

const BUTTONS = (
  <>
    <Select.Item<tls.TransportType> itemKey="tls">TLS</Select.Item>
    <Select.Item<tls.TransportType> itemKey="plaintext">Plain text</Select.Item>
  </>
);

export type TransportButtonsFieldProps = Omit<TransportFieldProps, "items">;

/** Selects TLS or plain text with buttons, and shows the fields of a TLS connection. */
export const TransportButtonsField = ({
  path,
  rack,
  name,
}: TransportButtonsFieldProps): ReactElement => {
  const { set } = Form.useContext();
  const type = Form.useFieldValue(path.type);
  const handleType = (next: tls.TransportType) =>
    set(
      path,
      next === "tls"
        ? { type: next, serverTrust: { type: "system_roots" } }
        : { type: next },
    );
  return (
    <>
      <Form.Field path={path.type} label="Transport" padHelpText={false}>
        {({ value }) => (
          <Select.Buttons<tls.TransportType> value={value} onChange={handleType}>
            {BUTTONS}
          </Select.Buttons>
        )}
      </Form.Field>
      {type === "tls" && (
        <Field path={deep.variant(path, "type", "tls")} rack={rack} name={name} />
      )}
    </>
  );
};
