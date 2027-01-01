// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { opcua } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import {
  DriverCertificate,
  PinnedThumbprint,
  ServerCertificate,
} from "@/feature/opcua/device/Certificate";
import { NETWORK } from "@/feature/opcua/device/network";
import type { CertificateInfo } from "@/feature/opcua/device/scan";
import {
  SecurityPolicyWarning,
  SelectSecurityPolicy,
} from "@/feature/opcua/device/SelectSecurityPolicy";
import type { SecurityPolicy } from "@/feature/opcua/device/types";
import { Endpoints } from "@/feature/opcua/server/Endpoints";
import type { FormValues } from "@/feature/opcua/server/form";
import { Certificate } from "@/platform/certificate";

const path = deep.path<FormValues>();

const SECURITY = path.connection.security;
const SECURED = deep.variant(SECURITY, "mode", "sign");
const CLIENT_CERTIFICATE = SECURED.clientCertificate;
const PINNED = deep.variant(SECURED.serverTrust, "type", "pinned");

type Mode = opcua.server.Security["mode"];

const DEFAULT_POLICY: opcua.server.SecurityPolicy = "Basic256Sha256";

/** @returns the security in the mode, with the secured settings it already had. */
const toMode = (prev: opcua.server.Security, mode: Mode): opcua.server.Security => {
  if (mode === "none") return { mode };
  if (prev.mode === "none")
    return { mode, policy: DEFAULT_POLICY, serverTrust: { type: "first_use" } };
  const { policy, clientCertificate, serverTrust } = prev;
  return { mode, policy, clientCertificate, serverTrust };
};

const ModeField = ({ value, onChange }: Input.Control<opcua.server.Security>) => (
  <Flex.Box x wrap justify="between" align="start" grow>
    <Select.Buttons<Mode>
      value={value.mode}
      onChange={(mode: Mode) => onChange(toMode(value, mode))}
    >
      <Select.Item<Mode> itemKey="none">None</Select.Item>
      <Select.Item<Mode> itemKey="sign">Sign</Select.Item>
      <Select.Item<Mode> itemKey="sign_and_encrypt">Sign and encrypt</Select.Item>
    </Select.Buttons>
    <Endpoints onSelect={onChange} />
  </Flex.Box>
);

const renderMode = Component.renderProp(ModeField);

const PolicyField = ({
  value,
  onChange,
}: Input.Control<opcua.server.SecurityPolicy>) => (
  <>
    <SelectSecurityPolicy
      value={value}
      onChange={(policy: SecurityPolicy) =>
        onChange(opcua.server.securityPolicyZ.parse(policy))
      }
    />
    <SecurityPolicyWarning policy={value} />
  </>
);

const renderPolicy = Component.renderProp(PolicyField);

type Source = "driver" | "certificate";

type TrustType = opcua.server.Trust["type"];

const TRUST_DEFAULTS: Record<TrustType, opcua.server.Trust> = {
  first_use: { type: "first_use" },
  pinned: { type: "pinned", certificate: "", unconfirmed: false },
  validation_disabled: { type: "validation_disabled" },
};

const TrustField = ({ value, onChange }: Input.Control<opcua.server.Trust>) => (
  <Select.Buttons<TrustType>
    value={value.type}
    onChange={(type: TrustType) => onChange(TRUST_DEFAULTS[type])}
  >
    <Select.Item<TrustType> itemKey="first_use">First certificate</Select.Item>
    <Select.Item<TrustType> itemKey="pinned">Pinned certificate</Select.Item>
    <Select.Item<TrustType> itemKey="validation_disabled">Any certificate</Select.Item>
  </Select.Buttons>
);

const renderTrust = Component.renderProp(TrustField);

export interface SecurityProps {
  /** The certificate that the server presented on the last failed test. */
  offer: CertificateInfo | null;
  /** Pins the offered certificate and saves the server. */
  onTrust: (offer: CertificateInfo) => void;
  /** Confirms the pinned certificate and saves the server. */
  onConfirm: () => void;
  /** Why the server rejected the client certificate on the last test. */
  rejection: string | null;
}

/** The message security fields of the connect form of a typed OPC UA server. */
export const Security = ({
  offer,
  onTrust,
  onConfirm,
  rejection,
}: SecurityProps): ReactElement => {
  const security = Form.useFieldValue(SECURITY);
  const name = Form.useFieldValue(path.name) || NETWORK.title;
  const rack = Form.useFieldValue(path.rack);
  const { set } = Form.useContext();
  if (security.mode === "none")
    return (
      <Form.Field path={SECURITY} label="Message security" padHelpText={false}>
        {renderMode}
      </Form.Field>
    );
  const source: Source = security.clientCertificate == null ? "driver" : "certificate";
  const handleSourceChange = (next: Source) =>
    set(CLIENT_CERTIFICATE, next === "driver" ? undefined : "");
  const trust = security.serverTrust;
  return (
    <>
      <Form.Field path={SECURITY} label="Message security" padHelpText={false}>
        {renderMode}
      </Form.Field>
      <Form.Field path={SECURED.policy} label="Policy" padHelpText={false}>
        {renderPolicy}
      </Form.Field>
      <Input.Item
        label="Client certificate"
        status={rejection == null ? undefined : "error"}
        helpText={rejection ?? undefined}
      >
        <Flex.Box y gap={2}>
          <Select.Buttons<Source> value={source} onChange={handleSourceChange}>
            <Select.Item<Source> itemKey="driver">Driver certificate</Select.Item>
            <Select.Item<Source> itemKey="certificate">Saved certificate</Select.Item>
          </Select.Buttons>
          {source === "driver" && <DriverCertificate rack={rack} />}
        </Flex.Box>
      </Input.Item>
      {source === "certificate" && (
        <Certificate.Field
          path={deep.present(CLIENT_CERTIFICATE)}
          label="Certificate"
          defaultName={`${name} client certificate`}
          rack={rack}
          padHelpText={false}
          privateKeyRequired
        />
      )}
      <Form.Field path={SECURED.serverTrust} label="Trust" padHelpText={false}>
        {renderTrust}
      </Form.Field>
      {trust.type === "pinned" && (
        <>
          <Certificate.Field
            path={PINNED.certificate}
            label="Server certificate"
            defaultName={`${name} server certificate`}
            rack={rack}
            padHelpText={false}
            // A person who picks a certificate vouches for it.
            onChange={() => set(PINNED.unconfirmed, false)}
          />
          <PinnedThumbprint
            certificate={trust.certificate}
            // An offer replaces the pinned certificate, so only it asks for trust.
            unconfirmed={trust.unconfirmed && offer == null}
            onTrust={onConfirm}
          />
        </>
      )}
      {trust.type !== "validation_disabled" && (
        <ServerCertificate
          trusted={trust.type === "pinned" && trust.certificate !== ""}
          offer={offer}
          onTrust={onTrust}
        />
      )}
    </>
  );
};
