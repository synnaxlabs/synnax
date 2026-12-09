// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { record } from "@synnaxlabs/x";

type SecurityPolicy = opcua.server.SecurityPolicy;

/** The names of the security policies. */
export const SECURITY_POLICY_NAMES: Record<SecurityPolicy, string> = {
  Basic256Sha256: "Basic 256-bit with SHA-256",
  Aes128_Sha256_RsaOaep: "AES 128-bit with SHA-256",
  Aes256_Sha256_RsaPss: "AES 256-bit with SHA-256",
  Basic256: "Basic 256-bit (deprecated)",
  Basic128Rsa15: "Basic 128-bit RSA (deprecated)",
};

export interface SelectSecurityPolicyProps extends Omit<
  Select.SingleSimpleProps<SecurityPolicy>,
  "resourceName" | "children"
> {}

/** Selects a security policy. */
export const SelectSecurityPolicy = (props: SelectSecurityPolicyProps) => (
  <Select.Simple<SecurityPolicy> resourceName="security policy" {...props}>
    {record.entries(SECURITY_POLICY_NAMES).map(([policy, name]) => (
      <Select.Item key={policy} itemKey={policy}>
        {name}
      </Select.Item>
    ))}
  </Select.Simple>
);

const DEPRECATED_SECURITY_POLICIES = new Set<SecurityPolicy>([
  "Basic256",
  "Basic128Rsa15",
]);

export interface SecurityPolicyWarningProps {
  policy: SecurityPolicy;
}

/** Warns under the policy field when the policy is deprecated. */
export const SecurityPolicyWarning = ({ policy }: SecurityPolicyWarningProps) =>
  DEPRECATED_SECURITY_POLICIES.has(policy) ? (
    <Input.HelpText variant="warning">
      This policy uses SHA-1, which is not safe. Select a SHA-256 policy if the server
      supports one.
    </Input.HelpText>
  ) : null;
