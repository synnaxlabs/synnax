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

import { Certificate } from "@/platform/certificate";

const TRUST_ITEMS = (
  <>
    <Select.Item itemKey="system_roots">System roots</Select.Item>
    <Select.Item itemKey="certificate_authority">Certificate authority</Select.Item>
    <Select.Item itemKey="validation_disabled">No validation</Select.Item>
  </>
);

export interface FieldProps {
  /** The path to the TLS configuration in the form values. */
  path: deep.Path<tls.TLS>;
  /** The rack of the device. The certificate fields list only this rack's files. */
  rack: rack.Key;
  /** The name of the device. A created certificate's name starts with it. */
  name: string;
}

/**
 * The fields of a TLS connection: which server certificates to trust, and an optional
 * client certificate.
 */
export const Field = ({ path, rack, name }: FieldProps): ReactElement => {
  const { set, remove } = Form.useContext();
  const trust = Form.useFieldValue(path.serverTrust);
  const clientCertificate = Form.useFieldValue(path.clientCertificate, {
    optional: true,
  });
  const handleTrust = (type: tls.ServerTrustType) =>
    set(
      path.serverTrust,
      type === "certificate_authority" ? { type, certificate: "" } : { type },
    );
  const handleClientCertificate = (presented: boolean) =>
    presented ? set(path.clientCertificate, "") : remove(path.clientCertificate);
  return (
    <>
      <Input.Item
        label="Server trust"
        padHelpText={false}
        helpText={
          trust.type === "validation_disabled"
            ? "Use only to troubleshoot. The connection then accepts any server."
            : undefined
        }
        status={trust.type === "validation_disabled" ? "warning" : undefined}
      >
        <Select.Simple<tls.ServerTrustType>
          value={trust.type}
          onChange={handleTrust}
          resourceName="server trust"
        >
          {TRUST_ITEMS}
        </Select.Simple>
      </Input.Item>
      {trust.type === "certificate_authority" && (
        <Certificate.Field
          path={
            deep.variant(path.serverTrust, "type", "certificate_authority").certificate
          }
          label="Certificate authority"
          defaultName={`${name} certificate authority`}
          rack={rack}
          padHelpText={false}
        />
      )}
      <Input.Item label="Client certificate" padHelpText={false}>
        <Input.Checkbox
          value={clientCertificate != null}
          onChange={handleClientCertificate}
        />
      </Input.Item>
      {clientCertificate != null && (
        <Certificate.Field
          path={deep.present(path.clientCertificate)}
          label="Certificate"
          defaultName={`${name} client certificate`}
          rack={rack}
          padHelpText={false}
          privateKeyRequired
        />
      )}
    </>
  );
};
