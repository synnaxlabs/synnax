// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type KeyObject, sign as nodeSign } from "node:crypto";

import { GetPublicKeyCommand, type KMSClient, SignCommand } from "@aws-sdk/client-kms";
import { license } from "@synnaxlabs/client";
import { binary } from "@synnaxlabs/x";

/** Algorithm is a JWS algorithm the Core verifies a license key with. */
export type Algorithm = "ML-DSA-44" | "ML-DSA-87";

// Node names a key type in lower case, and KMS names a key spec in upper snake case.
const ALGORITHMS: Record<string, Algorithm> = {
  "ml-dsa-44": "ML-DSA-44",
  ML_DSA_44: "ML-DSA-44",
  "ml-dsa-87": "ML-DSA-87",
  ML_DSA_87: "ML-DSA-87",
};

const algorithmOf = (name: string | undefined): Algorithm => {
  const algorithm = ALGORITHMS[name ?? ""];
  if (algorithm == null)
    throw new Error(`unsupported license signing key ${String(name)}`);
  return algorithm;
};

/** Signer produces a raw ML-DSA signature over a JWS signing input. */
export interface Signer {
  /** kid names the public key a Core verifies the signature with. */
  kid: string;
  /** algorithm returns the parameter set of the signing key. */
  algorithm: () => Promise<Algorithm>;
  sign: (input: Uint8Array) => Promise<Uint8Array>;
}

const base64url = (data: Uint8Array | string): string =>
  Buffer.from(data).toString("base64url");

/**
 * sign encodes the claims as a compact JWS, keyed as the Core reads them. The header
 * names the algorithm of the signer's key.
 */
export const sign = async (
  signer: Signer,
  claims: license.License,
): Promise<string> => {
  const header = base64url(
    JSON.stringify({ alg: await signer.algorithm(), typ: "JWT", kid: signer.kid }),
  );
  const payload = base64url(binary.JSON_CODEC.encodeString(claims, license.licenseZ));
  const input = `${header}.${payload}`;
  const signature = await signer.sign(new TextEncoder().encode(input));
  return `${input}.${base64url(signature)}`;
};

export interface KMSArgs {
  client: KMSClient;
  keyID: string;
  kid: string;
}

/**
 * kms signs with an ML-DSA key that never leaves AWS KMS. It reads the parameter set
 * of the key from KMS, so the header always matches the key.
 */
export const kms = ({ client, keyID, kid }: KMSArgs): Signer => {
  let algorithm: Promise<Algorithm> | undefined;
  return {
    kid,
    algorithm: async () => {
      algorithm ??= client
        .send(new GetPublicKeyCommand({ KeyId: keyID }))
        .then((out) => algorithmOf(out.KeySpec));
      return await algorithm;
    },
    sign: async (input) => {
      const out = await client.send(
        new SignCommand({
          KeyId: keyID,
          Message: input,
          MessageType: "RAW",
          SigningAlgorithm: "ML_DSA_SHAKE_256",
        }),
      );
      if (out.Signature == null) throw new Error("KMS returned no signature");
      return out.Signature;
    },
  };
};

/** local signs with an in-process ML-DSA private key. For tests only. */
export const local = (privateKey: KeyObject, kid: string): Signer => {
  const algorithm = algorithmOf(privateKey.asymmetricKeyType);
  return {
    kid,
    algorithm: async () => algorithm,
    sign: async (input) => new Uint8Array(nodeSign(null, input, privateKey)),
  };
};
