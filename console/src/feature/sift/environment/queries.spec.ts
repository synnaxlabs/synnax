// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, sift } from "@synnaxlabs/client";
import { createTestClient, waitForStreamLive } from "@synnaxlabs/client/testutil";
import { renderHookSuspended } from "@synnaxlabs/pluto/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createAPIKey, createEnvironment, createRack } from "@/feature/sift/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const path = deep.path<Sift.Environment.FormValues>();

const client = createTestClient();

describe("Sift environment queries", async () => {
  const rack = await createRack(client);

  it("should retrieve the environment with its status", async () => {
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => Sift.Environment.useRetrieve({ key: env.key }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.data?.key).toBe(env.key));
    expect(result.current.data?.status?.owner).toEqual(
      sift.environment.resourceID(env.key),
    );
  });

  it("should rename the environment and keep its other fields", async () => {
    const name = uniqueName("Production");
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Sift.Environment.useRename(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ key: env.key, name });
    });
    const got = await client.sift.environments.retrieve({ key: env.key });
    expect(got.name).toBe(name);
    expect(got.address).toEqual(env.address);
    expect(got.apiKey).toBe(env.apiKey);
  });

  it("should delete the environment", async () => {
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Sift.Environment.useDelete(), { wrapper });
    await act(async () => {
      await result.current.updateAsync(env.key);
    });
    await expect(client.sift.environments.retrieve({ key: env.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should reset the form when another client changes the environment", async () => {
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    await waitForStreamLive(client.connection);
    const { result } = renderHook(
      () => Sift.Environment.useForm({ query: { key: env.key } }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.form.value().name).toBe(env.name));
    const renamed = uniqueName("renamed");
    await createTestClient().sift.environments.dispatch(
      env.key,
      sift.environment.set({ path: ["name"], value: renamed }),
    );
    await waitFor(() => expect(result.current.form.value().name).toBe(renamed));
  });

  it("should edit an environment that a lost create response stored", async () => {
    const name = uniqueName("Recovered");
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        Sift.Environment.useForm({
          query: null,
          initialValues: { ...env, apiKey: env.apiKey ?? "", name },
        }),
      { wrapper },
    );
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const got = await client.sift.environments.retrieve({ key: env.key });
    expect(got.name).toBe(name);
    expect(got.address).toEqual(env.address);
  });

  it("should set the API key of an environment that has none", async () => {
    const env = await client.sift.environments.create({
      rack: rack.key,
      name: uniqueName("sift_env"),
      address: { host: "api.siftstack.com" },
    });
    expect(env.apiKey).toBeUndefined();
    const apiKey = await createAPIKey(client);
    // A client made after the create has no cached copy, so the form retrieves it.
    const fresh = createTestClient();
    const wrapper = await createAsyncSynnaxWrapper({ client: fresh });
    const { result } = await renderHookSuspended(
      () => Sift.Environment.useForm({ query: { key: env.key } }),
      { wrapper },
    );
    expect(result.current.form.value().name).toBe(env.name);
    expect(result.current.form.value().apiKey).toBe("");
    await act(async () => expect(await result.current.saveAsync()).toBe(false));
    act(() => {
      result.current.form.set(path.apiKey, apiKey.key);
    });
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    const got = await fresh.sift.environments.retrieve({ key: env.key });
    expect(got.apiKey).toBe(apiKey.key);
  });

  it("should send the same key on a retry after the Core refuses a create", async () => {
    const other = await client.racks.create({ name: uniqueName("rack") });
    const apiKey = await createAPIKey(client);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () =>
        Sift.Environment.useForm({
          query: null,
          initialValues: {
            ...Sift.Environment.ZERO_FORM_VALUES,
            name: uniqueName("sift_env"),
            rack: other.key,
            address: { host: "api.siftstack.com" },
            apiKey: apiKey.key,
          },
        }),
      { wrapper },
    );
    await act(async () => expect(await result.current.saveAsync()).toBe(false));
    const key = result.current.form.value().key;
    expect(key).not.toBe("");
    act(() => {
      result.current.form.set(path.rack, rack.key);
    });
    await act(async () => expect(await result.current.saveAsync()).toBe(true));
    expect(result.current.form.value().key).toBe(key);
    const got = await client.sift.environments.retrieve({ key });
    expect(got.rack).toBe(rack.key);
  });
});
