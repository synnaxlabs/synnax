// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { certificate, rack } from "@synnaxlabs/client";
import { CERTIFICATE, createTestClient } from "@synnaxlabs/client/testutil";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, beforeAll, describe, expect, it } from "vitest";
import type { z } from "zod";

import { Certificate } from "@/certificate";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  let rackKey: rack.Key;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    rackKey = (await client.racks.create({ name: "Certificate queries" })).key;
  });

  const createCertificate = async (name: string): Promise<certificate.Certificate> =>
    await client.certificates.create({
      name,
      source: "file",
      path: "/etc/synnax/client.crt",
      rack: rackKey,
    });

  describe("useList", () => {
    it("should list certificates by name and move a renamed one", async () => {
      const prefix = id.create();
      const b = await createCertificate(`${prefix} b`);
      const a = await createCertificate(`${prefix} a`);
      const { result } = renderHook(
        () => Certificate.useList({ query: { key: [b.key, a.key] } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([a.key, b.key]));
      expect(result.current.getItem(a.key)).toEqual(a);
      await client.certificates.rename(a.key, `${prefix} c`);
      await waitFor(() => expect(result.current.data).toEqual([b.key, a.key]));
    });

    it("should find a certificate by a search term", async () => {
      const name = `${id.create()} broker`;
      const created = await createCertificate(name);
      const { result } = renderHook(() => Certificate.useList(), { wrapper });
      act(() => result.current.search(name));
      await waitFor(() => expect(result.current.data).toContain(created.key));
    });

    it("should add a certificate that matches a search when it is created", async () => {
      const prefix = id.create();
      const { result } = renderHook(() => Certificate.useList(), { wrapper });
      act(() => result.current.search(prefix));
      await waitFor(() => expect(result.current.answered).toBe(true));
      const created = await createCertificate(`${prefix} created`);
      await waitFor(() => expect(result.current.data).toContain(created.key));
    });

    it("should remove a certificate when it is deleted", async () => {
      const created = await createCertificate("deleted after list");
      const { result } = renderHook(
        () => Certificate.useList({ query: { key: [created.key] } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([created.key]));
      await client.certificates.delete(created.key);
      await waitFor(() => expect(result.current.data).toEqual([]));
    });
  });

  describe("use", () => {
    it("should retrieve a certificate by key", async () => {
      const created = await createCertificate("retrieve");
      const { result } = await renderHookSuspended(
        () => Certificate.use({ key: created.key }),
        { wrapper },
      );
      expect(result.current).toEqual(created);
    });

    it("should update when the certificate is renamed", async () => {
      const renamed = `after rename ${id.create()}`;
      const created = await createCertificate("before rename");
      const { result } = await renderHookSuspended(
        () => Certificate.use({ key: created.key }),
        { wrapper },
      );
      await act(async () => {
        await client.certificates.rename(created.key, renamed);
      });
      await waitFor(() => expect(result.current.name).toEqual(renamed));
    });
  });

  describe("useCreateForm", () => {
    const path = Certificate.createFormPath;

    type Values = z.infer<typeof Certificate.createFormSchema>;

    const renderCreateForm = ({ name = "", ...values }: Partial<Values>) => {
      const { result } = renderHook(
        () =>
          Certificate.useCreateForm({
            query: null,
            initialValues: { ...Certificate.ZERO_CREATE_FORM_VALUES, ...values },
          }),
        { wrapper },
      );
      act(() => result.current.form.set(path.name, name));
      return result;
    };

    it("should create a stored certificate with the trimmed name and its private key", async () => {
      const name = `new certificate ${id.create()}`;
      const result = renderCreateForm({ name: ` ${name} `, ...CERTIFICATE });
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      const { key } = result.current.form.value();
      assert(key != null);
      const created = await client.certificates.retrieve(key);
      assert(created.source === "stored");
      expect(created.name).toBe(name);
      expect(created.details.subject).toContain("Synnax Test Client");
      expect(created.privateKey).toBeDefined();
    });

    it("should keep the details of a file only for the path that has them", async () => {
      const details = {
        subject: "CN=client",
        issuer: "CN=ca",
        notBefore: TimeStamp.now(),
        notAfter: TimeStamp.now().add(TimeSpan.days(1)),
        sha1: "",
        sha256: "",
      };
      const picked = { path: "/etc/synnax/client.crt", details };
      const save = async (path: string) => {
        const result = renderCreateForm({
          name: `file certificate ${id.create()}`,
          source: "file",
          path,
          rack: rackKey,
          picked,
        });
        await act(async () => {
          expect(await result.current.saveAsync()).toBe(true);
        });
        const { key } = result.current.form.value();
        assert(key != null);
        const created = await client.certificates.retrieve(key);
        assert(created.source === "file");
        return created.details?.subject;
      };
      expect(await save(picked.path)).toBe("CN=client");
      expect(await save("/etc/synnax/other.crt")).toBeUndefined();
    });

    it("should create nothing for a name that another certificate has", async () => {
      const existing = await createCertificate(`taken ${id.create()}`);
      const result = renderCreateForm({ name: existing.name, ...CERTIFICATE });
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(false);
      });
      expect(result.current.form.value().key).toBeUndefined();
    });

    it("should refuse a blank name, an empty certificate, and a missing required key", () => {
      const result = renderCreateForm({ name: "  ", privateKeyRequired: true });
      act(() => {
        expect(result.current.form.validate()).toBe(false);
      });
      const { form } = result.current;
      expect(form.get(path.name).status.message).toBe("Name is required");
      expect(form.get(path.pem).status.message).toBe("Certificate is required");
      expect(form.get(path.privateKeyPem).status.message).toBe(
        "Private key is required",
      );
    });
  });

  describe("useRename", () => {
    it("should rename a certificate", async () => {
      const renamed = `after rename ${id.create()}`;
      const created = await createCertificate("before rename");
      const { result } = renderHook(() => Certificate.useRename(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: created.key, name: renamed });
      });
      expect(result.current.variant).toEqual("success");
      const retrieved = await createTestClient().certificates.retrieve(created.key);
      expect(retrieved.name).toEqual(renamed);
    });
  });

  describe("useDelete", () => {
    it("should delete a certificate", async () => {
      const created = await createCertificate("delete");
      const { result } = renderHook(() => Certificate.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(
        createTestClient().certificates.retrieve(created.key),
      ).rejects.toThrow(`certificate with key ${created.key} not found`);
    });

    it("should run afterOptimistic before the delete commits", async () => {
      const created = await createCertificate("optimistic delete");
      const order: string[] = [];
      const { result } = renderHook(
        () =>
          Certificate.useDelete({
            afterOptimistic: () => {
              order.push("optimistic");
            },
            afterSuccess: () => {
              order.push("success");
            },
          }),
        { wrapper },
      );
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(order).toEqual(["optimistic", "success"]);
    });
  });
});
