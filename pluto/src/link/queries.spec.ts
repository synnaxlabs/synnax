// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type secret } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeAll, describe, expect, it } from "vitest";

import { Link } from "@/link";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("queries", () => {
  let wrapper: FC<PropsWithChildren>;
  const links: link.Key[] = [];
  const secrets: secret.Key[] = [];

  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  afterEach(async () => {
    cleanup();
    await client.links.delete(links.splice(0));
    await client.secrets.delete(secrets.splice(0));
  });

  /** Creates a link that never connects. */
  const createLink = async (name: string): Promise<link.Link> => {
    const secret = await client.secrets.create({
      name,
      source: "stored",
      value: "key",
    });
    secrets.push(secret.key);
    const created = await client.links.create({
      name,
      route: { type: "dial", address: { host: "central.example.com" } },
      secret: secret.key,
    });
    links.push(created.key);
    return created;
  };

  describe("useResultList", () => {
    it("should follow the links that match, each with its status", async () => {
      const name = id.create();
      const query = { where: { name: { eq: name } } };
      const { result } = renderHook(() => Link.useResultList(query), { wrapper });
      await waitFor(() => expect(result.current.data).toEqual([]));
      const { key } = await act(async () => await createLink(name));
      await waitFor(() =>
        expect(result.current.data?.[0]?.status?.details.link).toBe(key),
      );
      await act(async () => await client.links.delete(key));
      await waitFor(() => expect(result.current.data).toEqual([]));
      links.splice(0);
    });
  });

  describe("useList", () => {
    it("should list links by name, each with its status", async () => {
      const prefix = id.create();
      const b = await createLink(`${prefix} b`);
      const a = await createLink(`${prefix} a`);
      const { result } = renderHook(
        () => Link.useList({ query: { where: { key: { in: [b.key, a.key] } } } }),
        { wrapper },
      );
      act(() => result.current.more());
      await waitFor(() => expect(result.current.data).toEqual([a.key, b.key]));
      expect(result.current.getItem(a.key)?.status?.details.link).toBe(a.key);
    });

    it("should read a link outside the list with its status", async () => {
      const { key } = await createLink(id.create());
      const { result } = renderHook(() => Link.useList({ query: null }), { wrapper });
      act(() => {
        result.current.subscribe(() => {}, key);
      });
      await waitFor(() =>
        expect(result.current.getItem(key)?.status?.details.link).toBe(key),
      );
    });
  });

  describe("useResult", () => {
    it("should read a link with its status, and follow it", async () => {
      const { key } = await createLink(id.create());
      const { result } = renderHook(() => Link.useResult({ key }), { wrapper });
      await waitFor(() => expect(result.current.data?.status?.details.link).toBe(key));
      const name = id.create();
      await act(async () => {
        await client.links.dispatch(key, link.set({ path: ["name"], value: name }));
      });
      await waitFor(() => expect(result.current.data?.name).toBe(name));
    });
  });

  describe("useRename", () => {
    it("should rename a link", async () => {
      const { key } = await createLink(id.create());
      const { result } = renderHook(() => Link.useRename(), { wrapper });
      const name = id.create();
      await act(async () => {
        await result.current.updateAsync({ key, name });
      });
      expect((await client.links.retrieve({ key })).name).toBe(name);
    });
  });
});
