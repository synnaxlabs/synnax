// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createEnvironment } from "@/feature/sift/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Sift environment queries", async () => {
  const rack = await client.racks.create({ name: uniqueName("sift_rack") });

  it("should retrieve the environment with its status", async () => {
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(
      () => Sift.Environment.useRetrieve({ key: env.key }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.data?.key).toBe(env.key));
    expect(result.current.data?.status).toBeDefined();
  });

  it("should rename the environment and keep its other fields", async () => {
    const env = await createEnvironment(client, rack.key);
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Sift.Environment.useRename(), { wrapper });
    await act(async () => {
      await result.current.updateAsync({ key: env.key, name: "Production" });
    });
    const got = await client.sift.environments.retrieve({ key: env.key });
    expect(got.name).toBe("Production");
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
});
