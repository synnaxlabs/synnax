// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { certificate, rack, tls } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Certificate } from "@/platform/certificate";

export interface EncryptionFieldProps {
  /** The path to the transport in the form values. */
  path: deep.Path<tls.Transport>;
  /** The rack of the device. The certificate fields list only this rack's files. */
  rack: rack.Key;
  /** The name of the device. A created certificate's name starts with it. */
  name: string;
}

const ZERO_TLS: tls.Transport = { type: "tls", serverTrust: { type: "system_roots" } };

/**
 * Turns TLS on and off. With TLS, the servers to trust sit beside it, and the client
 * certificate, which most servers do not ask for, starts empty below it.
 */
export const EncryptionField = ({
  path,
  rack,
  name,
}: EncryptionFieldProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const transport = Form.useFieldValue(path);
  const secured = deep.variant(path, "type", "tls");
  const trust = transport.type === "tls" ? transport.serverTrust.type : null;
  const handleTrust = (type: tls.ServerTrustType) =>
    set(
      secured.serverTrust,
      type === "certificate_authority" ? { type, certificate: "" } : { type },
    );
  return (
    <>
      <Input.Item label="Encryption" padHelpText={false}>
        <Form.Halves>
          <Select.Buttons<tls.TransportType>
            value={transport.type}
            onChange={(type: tls.TransportType) =>
              set(path, type === "tls" ? ZERO_TLS : { type })
            }
          >
            <Select.Item<tls.TransportType> itemKey="plaintext">None</Select.Item>
            <Select.Item<tls.TransportType> itemKey="tls">TLS</Select.Item>
          </Select.Buttons>
          {trust != null && (
            <Input.Item label="Trust" padHelpText={false}>
              <Select.Simple<tls.ServerTrustType>
                value={trust}
                onChange={handleTrust}
                resourceName="trust"
              >
                <Select.Item itemKey="system_roots">System roots</Select.Item>
                <Select.Item itemKey="certificate_authority">
                  Certificate authority
                </Select.Item>
                <Select.Item itemKey="validation_disabled">Any server</Select.Item>
              </Select.Simple>
            </Input.Item>
          )}
        </Form.Halves>
      </Input.Item>
      {trust === "validation_disabled" && (
        <Form.Aligned>
          <Status.Summary
            variant="warning"
            level="small"
            message="Use only to troubleshoot. The connection then accepts any server."
          />
        </Form.Aligned>
      )}
      {trust === "certificate_authority" && (
        <Certificate.Field
          path={
            deep.variant(secured.serverTrust, "type", "certificate_authority")
              .certificate
          }
          label="Certificate authority"
          defaultName={`${name} certificate authority`}
          rack={rack}
          padHelpText={false}
        />
      )}
      {transport.type === "tls" && (
        <Form.Field<certificate.Key | undefined>
          path={secured.clientCertificate}
          label="Client certificate"
          padHelpText={false}
        >
          {({ value, onChange }) => (
            <Certificate.Select
              value={value ?? ""}
              onChange={(key) =>
                key === "" ? remove(secured.clientCertificate) : onChange(key)
              }
              defaultName={`${name} client certificate`}
              rack={rack}
              allowNone
              privateKeyRequired
            />
          )}
        </Form.Field>
      )}
    </>
  );
};
