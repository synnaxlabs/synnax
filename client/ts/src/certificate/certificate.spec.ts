// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { assert, describe, expect, it, vi } from "vitest";

import { certificate } from "@/certificate";
import { device } from "@/device";
import { NotFoundError, PathError, ValidationError } from "@/index";
import { query } from "@/query";
import { rack } from "@/rack";
import {
  CERTIFICATE,
  countRequests,
  createTestClient,
  expectLive,
  RECONCILE_RETRY,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const { pem: PEM, privateKeyPem: PRIVATE_KEY } = CERTIFICATE;
// A key that does not match the certificate.
const OTHER_PRIVATE_KEY = `-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQgCEpmg8mYhXe2mUBp
Zj5oeHcm37uA23Gal/ivbSzbF2ShRANCAAQoi1G7u+dFDR3/oMHvF2swFlLtpA9e
SUHP7pVz5CuFmHrTXcGKjGaN0e54b+eQR3sHOokr9B46aGQon8U6WZ1E
-----END PRIVATE KEY-----
`;
// A certificate with its own key, unlike PEM.
const OTHER_PEM = `-----BEGIN CERTIFICATE-----
MIIBpzCCAUygAwIBAgIUR/BnefwCZmu8RbvQc42Xg+KMpSIwCgYIKoZIzj0EAwIw
ODEgMB4GA1UEAwwXU3lubmF4IFRlc3QgUmVwbGFjZW1lbnQxFDASBgNVBAoMC1N5
bm5heCBMYWJzMCAXDTI2MTEzMDE2MzA1N1oYDzIxMjYxMTA2MTYzMDU3WjA4MSAw
HgYDVQQDDBdTeW5uYXggVGVzdCBSZXBsYWNlbWVudDEUMBIGA1UECgwLU3lubmF4
IExhYnMwWTATBgcqhkjOPQIBBggqhkjOPQMBBwNCAATCOi/2r/bks43EkzJJmGD3
T5iZamh1UJ6YnsQSHw/8NH3qJLODUlB0cChpJvioxOXUKRRqPb/UJ35Yj/Uzu27n
ozIwMDAdBgNVHQ4EFgQU49K8Rq2e+KsuvJMRbuGqV5Anz2owDwYDVR0TAQH/BAUw
AwEB/zAKBggqhkjOPQQDAgNJADBGAiEAo1RXtamP/r1O+AnyOboQELFnKRhTpREy
drkggjCtXOUCIQCzv8TpOUanXsDCw1Ls4+vHLnMOaAy55FI4Wxv0ukA/Lw==
-----END CERTIFICATE-----
`;
const SHA1 = "c67f3f9384d557875ab3dc59bea3d9e11239ea73";
const SHA256 = "20637df2df608327ed9cd031811c822513256444225a7bf655559f0baee4a970";

describe("Certificate", () => {
  describe("create", () => {
    it("should read the details of a stored certificate", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Broker CA",
        source: "stored",
        pem: PEM,
      });
      expect(c).toMatchObject({ name: "Broker CA", source: "stored", pem: PEM });
      assert(c.source === "stored");
      expect(c.privateKey).toBeUndefined();
      expect(c.details).toMatchObject({ sha1: SHA1, sha256: SHA256 });
      expect(c.details.subject).toBe("CN=Synnax Test Client,O=Synnax Labs");
      expect(c.details.issuer).toBe(c.details.subject);
      expect(c.details.notAfter.after(TimeStamp.now())).toBe(true);
      expect(c.details.notBefore.before(c.details.notAfter)).toBe(true);
    });

    it("should save a private key as a secret", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Client certificate",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const key = await client.secrets.retrieve(c.privateKey);
      expect(key.source).toBe("stored");
    });

    it("should be a use of its private key secret", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Used key",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      expect((await client.secrets.retrieve(privateKey)).uses).toBeUndefined();
      const [key] = await client.secrets.retrieve({
        key: [privateKey],
        includeUses: true,
      });
      expect(key.uses).toEqual([{ type: "certificate", key: c.key }]);
      expect((await client.secrets.retrieve(privateKey)).uses).toBeUndefined();
    });

    it("should be a use of its private key secret retrieved by key", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Used key by key",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      const key = await client.secrets.retrieve({ key: privateKey, includeUses: true });
      expect(key.uses).toEqual([{ type: "certificate", key: c.key }]);
      expect((await client.secrets.retrieve(privateKey)).uses).toBeUndefined();
    });

    it("should refuse a key that exists", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Before",
        source: "stored",
        pem: PEM,
      });
      await expect(client.certificates.create({ ...c, name: "After" })).rejects.toThrow(
        ValidationError,
      );
      expect((await createTestClient().certificates.retrieve(c.key)).name).toBe(
        "Before",
      );
    });

    it("should reject a private key that does not match the certificate", async () => {
      const client = createTestClient();
      const create = client.certificates.create({
        name: "Mismatched",
        source: "stored",
        pem: PEM,
        privateKeyPem: OTHER_PRIVATE_KEY,
      });
      await expect(create).rejects.toThrow(PathError);
      await expect(create).rejects.toThrow(
        "private_key_pem: does not match the certificate",
      );
    });

    it("should create a file certificate", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "File certificate" });
      const c = await client.certificates.create({
        name: "On disk",
        source: "file",
        certificatePath: "/etc/synnax/client.crt",
        privateKeyFile: "client.key",
        rack: r.key,
      });
      expect(c).toMatchObject({
        name: "On disk",
        source: "file",
        certificatePath: "/etc/synnax/client.crt",
        privateKeyFile: "client.key",
        rack: r.key,
      });
    });
  });

  describe("retrieve", () => {
    it("should retrieve certificates by key", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Retrieve" });
      const created = await client.certificates.create([
        { name: "Retrieve 1", source: "stored", pem: PEM },
        {
          name: "Retrieve 2",
          source: "file",
          certificatePath: "/tmp/a.crt",
          rack: r.key,
        },
      ]);
      const keys = created.map((c) => c.key);
      const retrieved = await createTestClient().certificates.retrieve(keys);
      expect(retrieved).toHaveLength(2);
      expect(await createTestClient().certificates.retrieve(keys[0])).toEqual(
        created[0],
      );
    });

    it("should retrieve the current uses past the cache", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Server",
        source: "stored",
        pem: PEM,
      });
      const r = await client.racks.create({ name: "Uses" });
      const dev = await client.devices.create({
        key: id.create(),
        rack: r.key,
        location: "opc.tcp://localhost:4840",
        make: "opc",
        model: "OPC UA",
        name: "Uses server",
        properties: { connection: { server_certificate: c.key } },
      });
      const withUses = await client.certificates.retrieve({
        key: c.key,
        includeUses: true,
      });
      expect(withUses.uses).toEqual([device.resourceID(dev.key)]);
      const cached = client.certificates.watch(c.key).getCached();
      assert(query.isLive(cached));
      expect(cached.uses).toBeUndefined();
      await client.devices.delete(dev.key);
      const after = await client.certificates.retrieve({
        key: c.key,
        includeUses: true,
      });
      expect(after.uses).toEqual([]);
    });

    it("should leave out a key that no certificate has in a filter", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Kept" });
      const c = await client.certificates.create({
        name: "Kept",
        source: "file",
        certificatePath: "/tmp/kept.crt",
        rack: r.key,
      });
      const retrieved = await createTestClient().certificates.retrieve({
        key: [c.key, uuid.create()],
      });
      expect(retrieved.map((r) => r.key)).toEqual([c.key]);
    });

    it("should retrieve the file certificates of a rack", async () => {
      const client = createTestClient();
      const [r, other] = await Promise.all([
        client.racks.create({ name: "Filtered" }),
        client.racks.create({ name: "Other" }),
      ]);
      const [kept] = await client.certificates.create([
        { name: "On rack", source: "file", certificatePath: "/a.crt", rack: r.key },
        {
          name: "On other rack",
          source: "file",
          certificatePath: "/b.crt",
          rack: other.key,
        },
        { name: "Stored", source: "stored", pem: PEM },
      ]);
      expect(
        await createTestClient().certificates.retrieve({ racks: [r.key] }),
      ).toEqual([kept]);
    });

    it("should add a file certificate of a watched rack to the watch", async () => {
      const client = createTestClient();
      const [r, other] = await Promise.all([
        client.racks.create({ name: "Watched" }),
        client.racks.create({ name: "Unwatched" }),
      ]);
      const list = client.certificates.watch({ racks: [r.key] });
      const off = list.onChange(() => {});
      try {
        expect((await list.retrieve()).records).toEqual([]);
        const [added] = await client.certificates.create([
          { name: "Watched", source: "file", certificatePath: "/a.crt", rack: r.key },
          {
            name: "Unwatched",
            source: "file",
            certificatePath: "/b.crt",
            rack: other.key,
          },
        ]);
        await vi.waitFor(() =>
          expect(expectLive(list.getCached()).records).toEqual([added]),
        );
      } finally {
        off();
      }
    });

    it("should retrieve the certificates with or without a private key", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Keyed" });
      const created = await client.certificates.create([
        { name: "Keyed", source: "stored", pem: PEM, privateKeyPem: PRIVATE_KEY },
        { name: "Bare", source: "stored", pem: PEM },
        {
          name: "Keyed file",
          source: "file",
          certificatePath: "/a.crt",
          privateKeyFile: "client.pem",
          rack: r.key,
        },
        { name: "Bare file", source: "file", certificatePath: "/b.crt", rack: r.key },
      ]);
      const key = created.map((c) => c.key);
      const retrieve = async (keyed: boolean) =>
        new Set(
          (await createTestClient().certificates.retrieve({ key, keyed })).map(
            (c) => c.key,
          ),
        );
      expect(await retrieve(true)).toEqual(new Set([key[0], key[2]]));
      expect(await retrieve(false)).toEqual(new Set([key[1], key[3]]));
    });

    it("should add a certificate with a private key to a watch of keyed ones", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Watched keyed" });
      const key = [uuid.create(), uuid.create(), uuid.create(), uuid.create()];
      const list = client.certificates.watch({ key, keyed: true });
      const off = list.onChange(() => {});
      try {
        expect((await list.retrieve()).records).toEqual([]);
        await client.certificates.create([
          {
            key: key[0],
            name: "Keyed",
            source: "stored",
            pem: PEM,
            privateKeyPem: PRIVATE_KEY,
          },
          { key: key[1], name: "Bare", source: "stored", pem: PEM },
          {
            key: key[2],
            name: "Keyed file",
            source: "file",
            certificatePath: "/a.crt",
            privateKeyFile: "client.pem",
            rack: r.key,
          },
          {
            key: key[3],
            name: "Bare file",
            source: "file",
            certificatePath: "/b.crt",
            rack: r.key,
          },
        ]);
        await vi.waitFor(() =>
          expect(
            new Set(expectLive(list.getCached()).records.map((c) => c.key)),
          ).toEqual(new Set([key[0], key[2]])),
        );
      } finally {
        off();
      }
    });

    it(
      "should fetch a list that reads uses again only for a foreign certificate it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const prefix = id.create();
        const otherName = id.create();
        const client = createTestClient();
        const writer = createTestClient();
        await waitForStreamLive(client.connection);
        const list = client.certificates.watch({
          name: { startsWith: prefix },
          includeUses: true,
        });
        // Lists the foreign certificate that the list with uses does not match.
        const others = client.certificates.watch({ name: { eq: otherName } });
        const offs = [list.onChange(() => {}), others.onChange(() => {})];
        try {
          await list.retrieve();
          await others.retrieve();
          const count = await countRequests(client);
          const other = await writer.certificates.create({
            name: otherName,
            source: "stored",
            pem: PEM,
          });
          await expect
            .poll(() => others.getCached()?.records.map(({ key }) => key))
            .toEqual([other.key]);
          // Past the debounce of a refetch that the certificate could start.
          await sleep.sleep(TimeSpan.milliseconds(250));
          const listFetches = count
            .to("/certificate/retrieve")
            .filter((req) => (req as { includeUses?: boolean }).includeUses === true);
          expect(listFetches).toHaveLength(0);
          const matched = await writer.certificates.create({
            name: `${prefix}-0`,
            source: "stored",
            pem: PEM,
          });
          await expect
            .poll(() =>
              list.getCached()?.records.map(({ key, uses }) => ({ key, uses })),
            )
            .toEqual([{ key: matched.key, uses: [] }]);
        } finally {
          offs.forEach((off) => off());
        }
      },
    );

    it("should search for certificates by name", async () => {
      const client = createTestClient();
      const name = `${id.create()} CA`;
      const created = await client.certificates.create({
        name,
        source: "stored",
        pem: PEM,
      });
      expect(await client.certificates.retrieve({ searchTerm: name })).toContainEqual(
        created,
      );
    });

    it("should retrieve a certificate by name", async () => {
      const name = `${id.create()} root`;
      const created = await createTestClient().certificates.create({
        name,
        source: "stored",
        pem: PEM,
      });
      expect(await createTestClient().certificates.retrieve(name)).toEqual(created);
    });

    it("should page certificates in name order with a cursor", async () => {
      const prefix = id.create();
      const created = await createTestClient().certificates.create(
        ["C", "A", "B"].map((n) => ({
          name: `${prefix} ${n}`,
          source: "stored" as const,
          pem: PEM,
        })),
      );
      const keys = created.map((c) => c.key);
      const order = { field: "name" as const };
      const client = createTestClient();
      const first = await client.certificates.retrieve({ key: keys, order, limit: 2 });
      expect(first.map((c) => c.name)).toEqual([`${prefix} A`, `${prefix} B`]);
      const last = first[1];
      const second = await client.certificates.retrieve({
        key: keys,
        order,
        after: { key: last.key, name: last.name },
      });
      expect(second.map((c) => c.name)).toEqual([`${prefix} C`]);
    });
  });

  describe("rename", () => {
    it("should rename a certificate", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Before",
        source: "stored",
        pem: PEM,
      });
      await client.certificates.rename(c.key, "After");
      const retrieved = await createTestClient().certificates.retrieve(c.key);
      expect(retrieved).toMatchObject({ name: "After", pem: PEM });
    });

    it("should update the cache of another client", async () => {
      const client = createTestClient();
      const remote = createTestClient();
      const c = await client.certificates.create({
        name: "Remote",
        source: "stored",
        pem: PEM,
      });
      expect((await client.certificates.retrieve(c.key)).name).toBe("Remote");
      const name = `renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await remote.certificates.rename(c.key, name);
      await expect
        .poll(async () => (await client.certificates.retrieve(c.key)).name)
        .toBe(name);
    });
  });

  describe("dispatch", () => {
    it("should refuse a set of the PEM before it sends", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Fixed",
        source: "stored",
        pem: PEM,
      });
      const send = spyOnSend(client);
      await expect(
        client.certificates.dispatch(
          c.key,
          certificate.set({ path: ["pem"], value: "x" }),
        ),
      ).rejects.toThrow('no editable field at "pem"');
      expect(requestsTo(send, "/certificate/dispatch")).toEqual([]);
    });
  });

  describe("replacePem", () => {
    it("should update the PEM and details in the cache of each client", async () => {
      const client = createTestClient();
      const remote = createTestClient();
      const c = await client.certificates.create({
        name: "Replaced",
        source: "stored",
        pem: PEM,
      });
      expect(await client.certificates.retrieve(c.key)).toMatchObject({ pem: PEM });
      await waitForStreamLive(client.connection);
      await remote.certificates.replacePem(c.key, OTHER_PEM);
      for (const cl of [client, remote])
        await expect
          .poll(async () => await cl.certificates.retrieve(c.key))
          .toMatchObject({
            pem: OTHER_PEM,
            details: { subject: "CN=Synnax Test Replacement,O=Synnax Labs" },
          });
    });

    it("should reject a PEM that does not match the private key", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Keyed",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      await expect(client.certificates.replacePem(c.key, OTHER_PEM)).rejects.toThrow(
        PathError,
      );
      expect(await createTestClient().certificates.retrieve(c.key)).toMatchObject({
        pem: PEM,
      });
    });
  });

  describe("delete", () => {
    it("should delete a certificate", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Delete",
        source: "stored",
        pem: PEM,
      });
      await client.certificates.delete(c.key);
      const res = createTestClient().certificates.retrieve(c.key);
      await expect(res).rejects.toThrow(NotFoundError);
      await expect(res).rejects.toThrow(`certificate with key ${c.key} not found`);
    });

    it("should drop its private key from the secrets cache", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "Cached key",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      await client.secrets.retrieve(privateKey);
      await waitForStreamLive(client.connection);
      await createTestClient().certificates.delete(c.key);
      await expect
        .poll(async () => {
          try {
            await client.secrets.retrieve(privateKey);
            return false;
          } catch (e) {
            return NotFoundError.matches(e);
          }
        })
        .toBe(true);
    });

    it("should refuse to delete a private key that a certificate uses", async () => {
      const client = createTestClient();
      const c = await client.certificates.create({
        name: "In use",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      const del = client.secrets.delete(privateKey);
      await expect(del).rejects.toThrow(ValidationError);
      await expect(del).rejects.toThrow(
        "cannot delete secret In use private key because certificate In use uses it " +
          "as its private_key",
      );
      const retrieved = await createTestClient().secrets.retrieve(privateKey);
      expect(retrieved.key).toBe(privateKey);
    });
  });

  describe("grant", () => {
    it("should grant a rack the private key of a certificate", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const c = await client.certificates.create({
        name: "Grant",
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const t = await client.tasks.create({
        name: "Grant scanner",
        type: "sift_scan",
        rack: r.key,
        config: { rate: 1 },
      });
      const grant = await client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [c.privateKey],
        command: { task: t.key, type: "test_connection" },
      });
      expect(grant).toHaveLength(36);
    });
  });
});
