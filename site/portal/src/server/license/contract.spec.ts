// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createPublicKey, generateKeyPairSync, verify } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

import { beforeAll, describe, expect, it } from "vitest";

import { build } from "@/server/license/claims";
import { local, sign } from "@/server/license/sign";
import { HASH_A, LICENSE, NOW } from "@/server/license/testutil";

// The Core's license spec reads the same fixtures. To regenerate the fixtures of one
// algorithm, run from site/portal:
// CONTRACT_REGENERATE=ml-dsa-87 pnpm exec vitest run \
//   src/server/license/contract.spec.ts
const TESTDATA = path.resolve(
  import.meta.dirname,
  "../../../../../core/pkg/service/license/testdata",
);
const KID = "contract";

const INPUTS = {
  license: { ...LICENSE, channels: 50, maxVersion: "0.62" },
  fingerprint: [HASH_A],
  now: NOW,
};

const decode = (segment: string): unknown =>
  JSON.parse(Buffer.from(segment, "base64url").toString());

describe.each([
  { type: "ml-dsa-44", alg: "ML-DSA-44", rawPublicKeyLength: 1312 },
  { type: "ml-dsa-87", alg: "ML-DSA-87", rawPublicKeyLength: 2592 },
] as const)("$alg license key contract", ({ type, alg, rawPublicKeyLength }) => {
  const publicKeyPath = path.join(TESTDATA, `${type}.pub`);
  const keyPath = path.join(TESTDATA, `${type}.lic`);
  // Every SPKI of one parameter set shares one prefix before the raw public key.
  const spkiPrefix = generateKeyPairSync(type)
    .publicKey.export({ format: "der", type: "spki" })
    .subarray(0, -rawPublicKeyLength);

  const regenerate = async (): Promise<void> => {
    const { privateKey, publicKey } = generateKeyPairSync(type);
    const spki = publicKey.export({ format: "der", type: "spki" });
    writeFileSync(
      publicKeyPath,
      `${spki.subarray(-rawPublicKeyLength).toString("base64")}\n`,
    );
    writeFileSync(keyPath, `${await sign(local(privateKey, KID), build(INPUTS))}\n`);
  };

  let parts: string[];
  let publicKey: ReturnType<typeof createPublicKey>;

  beforeAll(async () => {
    if (process.env.CONTRACT_REGENERATE === type) await regenerate();
    parts = readFileSync(keyPath, "utf8").trim().split(".");
    const raw = Buffer.from(readFileSync(publicKeyPath, "utf8").trim(), "base64");
    publicKey = createPublicKey({
      key: Buffer.concat([spkiPrefix, raw]),
      format: "der",
      type: "spki",
    });
  });

  it("should hold a signature the fixture public key verifies", () => {
    const [header, payload, signature] = parts;
    expect(
      verify(
        null,
        Buffer.from(`${header}.${payload}`),
        publicKey,
        Buffer.from(signature, "base64url"),
      ),
    ).toBe(true);
  });

  it("should carry the payload the portal signs today", async () => {
    const [, payload] = (
      await sign(
        { kid: KID, algorithm: async () => alg, sign: async () => new Uint8Array() },
        build(INPUTS),
      )
    ).split(".");
    expect(decode(parts[1])).toEqual(decode(payload));
  });

  it("should name the algorithm and the contract key in its header", () => {
    expect(decode(parts[0])).toEqual({ alg, typ: "JWT", kid: KID });
  });
});
