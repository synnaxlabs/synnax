// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { generateKeyPairSync, verify } from "node:crypto";

import {
  GetPublicKeyCommand,
  type KMSClient,
  type KeySpec,
  SignCommand,
} from "@aws-sdk/client-kms";
import { license } from "@synnaxlabs/client";
import { binary } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { kms, local, sign } from "@/server/license/sign";
import { CLAIMS } from "@/server/license/testutil";

const decode = (segment: string): unknown =>
  JSON.parse(Buffer.from(segment, "base64url").toString());

describe("sign", () => {
  const { privateKey, publicKey } = generateKeyPairSync("ml-dsa-87");
  const signer = local(privateKey, "test");

  describe.each([
    ["ml-dsa-44", "ML-DSA-44"],
    ["ml-dsa-87", "ML-DSA-87"],
  ] as const)("with an %s key", (type, alg) => {
    const pair = generateKeyPairSync(type);
    const typed = local(pair.privateKey, "test");

    it("should produce a compact JWS the public key verifies", async () => {
      const key = await sign(typed, CLAIMS);
      const [header, payload, signature] = key.split(".");
      const input = Buffer.from(`${header}.${payload}`);
      expect(
        verify(null, input, pair.publicKey, Buffer.from(signature, "base64url")),
      ).toBe(true);
    });

    it("should name the algorithm and key in the header", async () => {
      const [header] = (await sign(typed, CLAIMS)).split(".");
      expect(decode(header)).toEqual({ alg, typ: "JWT", kid: "test" });
    });

    it("should fail verification once the payload changes", async () => {
      const [header, , signature] = (await sign(typed, CLAIMS)).split(".");
      const payload = Buffer.from(JSON.stringify({ machines: 9 })).toString(
        "base64url",
      );
      const input = Buffer.from(`${header}.${payload}`);
      expect(
        verify(null, input, pair.publicKey, Buffer.from(signature, "base64url")),
      ).toBe(false);
    });
  });

  it("should refuse a key that is not ML-DSA-44 or ML-DSA-87", () => {
    const { privateKey: other } = generateKeyPairSync("ml-dsa-65");
    expect(() => local(other, "test")).toThrow("unsupported license signing key");
  });

  describe("kms", () => {
    const fake = (keySpec: KeySpec) => {
      const calls: string[] = [];
      const client = {
        send: async (command: GetPublicKeyCommand | SignCommand) => {
          calls.push(command.constructor.name);
          if (command instanceof GetPublicKeyCommand) return { KeySpec: keySpec };
          return { Signature: new Uint8Array([1]) };
        },
      } as unknown as KMSClient;
      return { signer: kms({ client, keyID: "arn", kid: "3" }), calls };
    };

    it("should name the parameter set of the KMS key in the header", async () => {
      const { signer: remote } = fake("ML_DSA_87");
      const [header] = (await sign(remote, CLAIMS)).split(".");
      expect(decode(header)).toEqual({ alg: "ML-DSA-87", typ: "JWT", kid: "3" });
    });

    it("should read the key spec from KMS only once", async () => {
      const { signer: remote, calls } = fake("ML_DSA_44");
      await sign(remote, CLAIMS);
      await sign(remote, CLAIMS);
      expect(calls).toEqual(["GetPublicKeyCommand", "SignCommand", "SignCommand"]);
    });

    it("should refuse a KMS key that is not ML-DSA-44 or ML-DSA-87", async () => {
      const { signer: remote } = fake("ML_DSA_65");
      await expect(sign(remote, CLAIMS)).rejects.toThrow(
        "unsupported license signing key ML_DSA_65",
      );
    });
  });

  it("should key the claims as the Core reads them", async () => {
    const [, payload] = (await sign(signer, { ...CLAIMS, maxVersion: "0.62" })).split(
      ".",
    );
    expect(Object.keys(decode(payload) as object).sort()).toEqual([
      "channels",
      "claims_version",
      "edition",
      "exp",
      "fingerprint_scheme",
      "fingerprints",
      "iat",
      "jti",
      "machines",
      "max_version",
      "organization",
      "required",
    ]);
  });

  it("should carry claims the client codec decodes back", async () => {
    const [, payload] = (await sign(signer, CLAIMS)).split(".");
    const json = Buffer.from(payload, "base64url").toString();
    expect(binary.JSON_CODEC.decodeString(json, license.licenseZ)).toEqual(CLAIMS);
  });

  it("should omit absent optional claims instead of writing null", async () => {
    const [, payload] = (await sign(signer, { ...CLAIMS, exp: undefined })).split(".");
    expect(decode(payload)).not.toHaveProperty("exp");
  });
});
