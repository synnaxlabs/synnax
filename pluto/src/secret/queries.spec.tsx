// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { secret } from "@synnaxlabs/client";
import { CERTIFICATE, createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { assert, beforeAll, describe, expect, it } from "vitest";

import { Errors } from "@/errors";
import { Flux } from "@/flux";
import { Secret } from "@/secret";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const client = createTestClient();

const createSecret = async (name: string): Promise<secret.Secret> =>
  await client.secrets.create({ name, source: "stored", value: "hunter2" });

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("useList", () => {
    it("should list secrets by name and move a renamed one", async () => {
      const prefix = id.create();
      const b = await createSecret(`${prefix} b`);
      const a = await createSecret(`${prefix} a`);
      const { result } = renderHook(
        () => Secret.useList({ query: { key: [b.key, a.key] } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([a.key, b.key]));
      expect(result.current.getItem(a.key)).toEqual(a);
      await client.secrets.rename(a.key, `${prefix} c`);
      await waitFor(() => expect(result.current.data).toEqual([b.key, a.key]));
    });

    it("should find a secret by a search term", async () => {
      const name = `${id.create()} password`;
      const created = await createSecret(name);
      const { result } = renderHook(() => Secret.useList(), { wrapper });
      act(() => result.current.search(name));
      await waitFor(() => expect(result.current.data).toContain(created.key));
    });

    it("should add a secret that matches a search when it is created", async () => {
      const prefix = id.create();
      const { result } = renderHook(() => Secret.useList(), { wrapper });
      act(() => result.current.search(prefix));
      await waitFor(() => expect(result.current.answered).toBe(true));
      const created = await createSecret(`${prefix} created`);
      await waitFor(() => expect(result.current.data).toContain(created.key));
    });

    it("should remove a secret when it is deleted", async () => {
      const created = await createSecret(`deleted after list ${id.create()}`);
      const { result } = renderHook(
        () => Secret.useList({ query: { key: [created.key] } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([created.key]));
      await client.secrets.delete(created.key);
      await waitFor(() => expect(result.current.data).toEqual([]));
    });
  });

  describe("use", () => {
    it("should retrieve a secret by key without its uses", async () => {
      const created = await createSecret(`retrieve ${id.create()}`);
      const { result } = await renderHookSuspended(
        () => Secret.use({ key: created.key }),
        { wrapper },
      );
      expect(result.current).toEqual(created);
      expect(result.current.uses).toBeUndefined();
    });

    it("should retrieve the resources that use a secret", async () => {
      const cert = await client.certificates.create({
        name: `Uses certificate ${id.create()}`,
        source: "stored",
        pem: CERTIFICATE.pem,
        privateKeyPem: CERTIFICATE.privateKeyPem,
      });
      assert(cert.source === "stored" && cert.privateKey != null);
      const { privateKey } = cert;
      const { result } = await renderHookSuspended(
        () => Secret.use({ key: privateKey, includeUses: true }),
        { wrapper },
      );
      expect(result.current.uses).toEqual([{ type: "certificate", key: cert.key }]);
    });

    it("should update a secret read with its uses when it is renamed", async () => {
      const renamed = `after rename ${id.create()}`;
      const created = await createSecret(`before rename ${id.create()}`);
      const { result } = await renderHookSuspended(
        () => Secret.use({ key: created.key, includeUses: true }),
        { wrapper },
      );
      expect(result.current.uses).toEqual([]);
      await act(async () => {
        await client.secrets.rename(created.key, renamed);
      });
      await waitFor(() => expect(result.current.name).toEqual(renamed));
      expect(result.current.uses).toEqual([]);
    });

    it("should throw a DeletedError when a secret read with its uses is deleted", async () => {
      const created = await createSecret(`deleted with uses ${id.create()}`);
      const caught: Error[] = [];
      const Fallback = ({ error }: Errors.FallbackProps): null => {
        caught.push(error);
        return null;
      };
      const Wrapper = wrapper;
      const BoundaryWrapper = ({ children }: PropsWithChildren): ReactElement => (
        <Wrapper>
          <Errors.SuspenseBoundary loading={null} FallbackComponent={Fallback}>
            {children}
          </Errors.SuspenseBoundary>
        </Wrapper>
      );
      const { result } = await renderHookSuspended(
        () => Secret.use({ key: created.key, includeUses: true }),
        { wrapper: BoundaryWrapper, onCaughtError: () => {} },
      );
      expect(result.current.uses).toEqual([]);
      await act(async () => {
        await client.secrets.delete(created.key);
      });
      await waitFor(() => expect(caught.length).toBeGreaterThan(0));
      const error = caught[0];
      assert(Flux.DeletedError.matches(error));
      expect(error.corpseName).toEqual(created.name);
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the uses of several secrets in one read", async () => {
      const cert = await client.certificates.create({
        name: `Multiple uses certificate ${id.create()}`,
        source: "stored",
        pem: CERTIFICATE.pem,
        privateKeyPem: CERTIFICATE.privateKeyPem,
      });
      assert(cert.source === "stored" && cert.privateKey != null);
      const unused = await createSecret(`multiple unused ${id.create()}`);
      const keys = [cert.privateKey, unused.key];
      const { result } = await renderHookSuspended(
        () => Secret.useMultiple({ key: keys, includeUses: true }),
        { wrapper },
      );
      const uses = new Map(result.current.map(({ key, uses }) => [key, uses]));
      expect(uses).toEqual(
        new Map([
          [cert.privateKey, [{ type: "certificate", key: cert.key }]],
          [unused.key, []],
        ]),
      );
    });

    it("should keep the uses of a secret when it is renamed", async () => {
      const renamed = `multiple after rename ${id.create()}`;
      const first = await createSecret(`multiple before rename ${id.create()}`);
      const second = await createSecret(`multiple untouched ${id.create()}`);
      const { result } = await renderHookSuspended(
        () => Secret.useMultiple({ key: [first.key, second.key], includeUses: true }),
        { wrapper },
      );
      await act(async () => {
        await client.secrets.rename(first.key, renamed);
      });
      await waitFor(() =>
        expect(result.current.map(({ name }) => name).sort()).toEqual([
          renamed,
          second.name,
        ]),
      );
      expect(result.current.map(({ uses }) => uses)).toEqual([[], []]);
    });

    it("should drop a secret from the read when it is deleted", async () => {
      const kept = await createSecret(`multiple kept ${id.create()}`);
      const deleted = await createSecret(`multiple deleted ${id.create()}`);
      const { result } = await renderHookSuspended(
        () => Secret.useMultiple({ key: [kept.key, deleted.key], includeUses: true }),
        { wrapper },
      );
      await act(async () => {
        await client.secrets.delete(deleted.key);
      });
      await waitFor(() =>
        expect(result.current.map(({ key }) => key)).toEqual([kept.key]),
      );
    });
  });

  describe("useMultiple without keys", () => {
    it("should read the uses of every secret and track additions and deletions", async () => {
      const cert = await client.certificates.create({
        name: `All uses certificate ${id.create()}`,
        source: "stored",
        pem: CERTIFICATE.pem,
        privateKeyPem: CERTIFICATE.privateKeyPem,
      });
      assert(cert.source === "stored" && cert.privateKey != null);
      const deleted = await createSecret(`all uses deleted ${id.create()}`);
      const { result } = await renderHookSuspended(
        () => Secret.useMultiple({ includeUses: true }),
        { wrapper },
      );
      const usesOf = (key: string) => result.current.find((s) => s.key === key)?.uses;
      expect(usesOf(cert.privateKey)).toEqual([{ type: "certificate", key: cert.key }]);
      expect(usesOf(deleted.key)).toEqual([]);
      const added = await act(async () => {
        await client.secrets.delete(deleted.key);
        return await createSecret(`all uses added ${id.create()}`);
      });
      await waitFor(() => {
        expect(usesOf(deleted.key)).toBeUndefined();
        expect(usesOf(added.key)).toEqual([]);
      });
    });
  });

  describe("useCreateForm", () => {
    const path = Secret.createFormPath;

    const renderCreateForm = (name: string, value = "hunter2") => {
      const { result } = renderHook(
        () =>
          Secret.useCreateForm({
            query: null,
            initialValues: { ...Secret.ZERO_CREATE_FORM_VALUES, value },
          }),
        { wrapper },
      );
      act(() => result.current.form.set(path.name, name));
      return result;
    };

    it("should create a stored secret with the trimmed name", async () => {
      const name = `new secret ${id.create()}`;
      const result = renderCreateForm(` ${name} `);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(true);
      });
      const { key } = result.current.form.value();
      assert(key != null);
      expect(await client.secrets.retrieve(key)).toMatchObject({
        name,
        source: "stored",
      });
    });

    it("should create nothing for a name that another secret has", async () => {
      const existing = await createSecret(`taken ${id.create()}`);
      const result = renderCreateForm(existing.name);
      await act(async () => {
        expect(await result.current.saveAsync()).toBe(false);
      });
      expect(result.current.form.value().key).toBeUndefined();
    });

    it("should refuse a blank name and an empty value", () => {
      const result = renderCreateForm("  ", "");
      act(() => {
        expect(result.current.form.validate()).toBe(false);
      });
      expect(result.current.form.get(path.name).status.message).toBe(
        "Name is required",
      );
      expect(result.current.form.get(path.value).status.message).toBe(
        "Value is required",
      );
    });
  });

  describe("useReplaceValue", () => {
    it("should replace the value of a stored secret", async () => {
      const original = await createSecret(`replace value ${id.create()}`);
      const { result } = renderHook(() => Secret.useReplaceValue(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: original.key, value: "hunter3" });
      });
      expect(result.current.variant).toEqual("success");
      const retrieved = await createTestClient().secrets.retrieve(original.key);
      expect(retrieved.name).toEqual(original.name);
      expect(retrieved.updated.after(original.updated)).toBe(true);
    });
  });

  describe("useRename", () => {
    it("should rename a secret", async () => {
      const renamed = `after rename ${id.create()}`;
      const created = await createSecret(`before rename ${id.create()}`);
      const { result } = renderHook(() => Secret.useRename(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: created.key, name: renamed });
      });
      expect(result.current.variant).toEqual("success");
      const retrieved = await createTestClient().secrets.retrieve(created.key);
      expect(retrieved.name).toEqual(renamed);
    });
  });

  describe("useDelete", () => {
    it("should delete a secret", async () => {
      const created = await createSecret(`delete ${id.create()}`);
      const { result } = renderHook(() => Secret.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(createTestClient().secrets.retrieve(created.key)).rejects.toThrow(
        `secret with key ${created.key} not found`,
      );
    });

    it("should run afterOptimistic before the delete commits", async () => {
      const created = await createSecret(`optimistic delete ${id.create()}`);
      const order: string[] = [];
      const { result } = renderHook(
        () =>
          Secret.useDelete({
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
