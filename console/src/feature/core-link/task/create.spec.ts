// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { link } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CoreLink } from "@/feature/core-link";
import { createWithHook } from "@/platform/task/testutil";
import { renderHookWithConsole } from "@/testutil";

const client = createTestClient();

const createLink = async (name: string): Promise<link.Link> => {
  const { key: secret } = await client.secrets.create({
    name: uniqueName("API key"),
    source: "stored",
    value: "key",
  });
  return await client.links.create({
    name,
    route: { type: "dial", address: { host: "core-a.example.com" } },
    secret,
  });
};

describe("CoreLink.Task create", () => {
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
  });

  it("should copy the whole Core to the given one", async () => {
    const { key, name: there } = await createLink(uniqueName("Central"));
    const { name, config } = await createWithHook(
      CoreLink.Task.useCreateCopy,
      CoreLink.Task.COPY_SCHEMAS,
      { deviceKey: key },
    );
    expect(name).toEqual(`Copy to ${there}`);
    expect(config).toMatchObject({
      link: key,
      sources: [{ every: 1, excluded: false }],
      keepsDeleted: false,
    });
    expect(config.from.isZero).toBe(true);
  });

  it("should take a Core that no task copies to", async () => {
    // A space sorts before every other name.
    const taken = await createLink(` a ${uniqueName("Central")}`);
    const free = await createLink(` b ${uniqueName("Central")}`);
    await createWithHook(CoreLink.Task.useCreateCopy, CoreLink.Task.COPY_SCHEMAS, {
      deviceKey: taken.key,
    });
    const { config } = await createWithHook(
      CoreLink.Task.useCreateCopy,
      CoreLink.Task.COPY_SCHEMAS,
    );
    expect(config.link).toEqual(free.key);
  });

  it("should say who can help when a person may not link a Core", async () => {
    const engineer = await createTestClientWithRole(client, "Engineer");
    // The specs share one Core, which holds the links of others.
    vi.spyOn(engineer.links, "retrieve").mockResolvedValue([]);
    const { result } = await renderHookWithConsole(
      () => ({
        create: CoreLink.Task.useCreateCopy(),
        notifications: Status.useNotifications(),
      }),
      { client: engineer },
    );
    act(() => result.current.create());
    await waitFor(() =>
      expect(result.current.notifications.statuses).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to create task",
          description:
            "This Core has no link to another one. Ask an Owner to link a Core first.",
        }),
      ),
    );
  });
});
