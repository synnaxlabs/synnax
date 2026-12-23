// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { CERTIFICATE, createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Secret } from "@/platform/secret";

const client = createTestClient();

describe("retrieveGrantItems", () => {
  it("should name each secret and skip an absent one", async () => {
    const a = await client.secrets.create({
      name: uniqueName("grant_secret"),
      source: "stored",
      value: "a",
    });
    expect(
      await Secret.retrieveGrantItems(client, { secrets: [a.key, undefined, null] }),
    ).toEqual({ secrets: [a.key], certificates: [] });
  });

  it("should name a stored certificate by the secret of its private key", async () => {
    const cert = await client.certificates.create({
      name: uniqueName("grant_certificate"),
      source: "stored",
      pem: CERTIFICATE.pem,
      privateKeyPem: CERTIFICATE.privateKeyPem,
    });
    const items = await Secret.retrieveGrantItems(client, {
      certificates: [cert.key, undefined],
    });
    if (cert.source !== "stored" || cert.privateKey == null)
      throw new Error("the certificate has no private key secret");
    expect(items).toEqual({ secrets: [cert.privateKey], certificates: [] });
  });

  it("should name a file certificate as a certificate", async () => {
    const rack = await client.racks.create({ name: uniqueName("grant_rack") });
    const cert = await client.certificates.create({
      name: uniqueName("grant_file_certificate"),
      source: "file",
      path: "/etc/client.der",
      privateKeyFile: "client.pem",
      rack: rack.key,
    });
    expect(
      await Secret.retrieveGrantItems(client, { certificates: [cert.key] }),
    ).toEqual({ secrets: [], certificates: [cert.key] });
  });

  it("should throw for a stored certificate with no private key", async () => {
    const cert = await client.certificates.create({
      name: uniqueName("grant_public_certificate"),
      source: "stored",
      pem: CERTIFICATE.pem,
    });
    await expect(
      Secret.retrieveGrantItems(client, { certificates: [cert.key] }),
    ).rejects.toThrow(`Certificate ${cert.name} has no private key.`);
  });
});
