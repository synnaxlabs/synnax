// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, zod } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { auth } from "@/auth";
import { certificate } from "@/certificate";
import { kafka } from "@/kafka";
import { secret } from "@/secret";

const VALUE = "made-up-value";

describe("sensitive fields", () => {
  it.each<[string, z.ZodType, unknown]>([
    [
      "a password sent with no username",
      auth.proofZ,
      { method: "password", username: "", password: VALUE },
    ],
    ["an API key", auth.proofZ, { method: "api_key", key: [VALUE] }],
    [
      "an OpenID Connect code, verifier, and nonce",
      auth.proofZ,
      { method: "oidc", code: VALUE, verifier: VALUE, nonce: VALUE },
    ],
    [
      "a Kafka password",
      kafka.saslZ,
      { mechanism: "plain", username: 1, password: VALUE },
    ],
    [
      "the private key of a new certificate",
      certificate.newZ,
      { source: "stored", privateKeyPem: VALUE },
    ],
    ["a new secret", secret.newZ, { source: "stored", value: VALUE }],
    [
      "a new value of a secret",
      secret.actionZ,
      { type: "replace_value", replaceValue: { value: [VALUE] } },
    ],
  ])("should redact %s in a parse error", (_, schema, input) => {
    let err: unknown;
    try {
      zod.parse(schema, input);
    } catch (e) {
      err = e;
    }
    expect(zod.ParseError.matches(err)).toBe(true);
    const { data } = errors.encode(err);
    expect(data).toContain("[redacted]");
    expect(data).not.toContain(VALUE);
  });
});
