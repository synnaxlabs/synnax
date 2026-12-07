// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua } from "@synnaxlabs/client";

export const MAKE = "opc";

/** The name a rack lists in its integrations when its Driver runs this one. */
export const INTEGRATION_KEY = "opc";

export type SecurityPolicy = opcua.server.SecurityPolicy;

export const BASIC128_RSA15_SECURITY_POLICY = "Basic128Rsa15" satisfies SecurityPolicy;
export const BASIC256_SECURITY_POLICY = "Basic256" satisfies SecurityPolicy;
export const BASIC256_SHA256_SECURITY_POLICY =
  "Basic256Sha256" satisfies SecurityPolicy;
export const AES128_SHA256_RSAOAEP_SECURITY_POLICY =
  "Aes128_Sha256_RsaOaep" satisfies SecurityPolicy;
export const AES256_SHA256_RSAPSS_SECURITY_POLICY =
  "Aes256_Sha256_RsaPss" satisfies SecurityPolicy;
