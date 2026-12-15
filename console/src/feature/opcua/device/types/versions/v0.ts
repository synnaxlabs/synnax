// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export const MAKE = "opc";

export const BASIC128_RSA15_SECURITY_POLICY = "Basic128Rsa15";
export const BASIC256_SECURITY_POLICY = "Basic256";
export const BASIC256_SHA256_SECURITY_POLICY = "Basic256Sha256";
export const AES128_SHA256_RSAOAEP_SECURITY_POLICY = "Aes128_Sha256_RsaOaep";
export const AES256_SHA256_RSAPSS_SECURITY_POLICY = "Aes256_Sha256_RsaPss";
export type SecurityPolicy =
  | "None"
  | typeof BASIC128_RSA15_SECURITY_POLICY
  | typeof BASIC256_SECURITY_POLICY
  | typeof BASIC256_SHA256_SECURITY_POLICY
  | typeof AES128_SHA256_RSAOAEP_SECURITY_POLICY
  | typeof AES256_SHA256_RSAPSS_SECURITY_POLICY;
