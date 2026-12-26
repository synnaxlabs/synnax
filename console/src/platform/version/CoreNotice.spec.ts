// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Version } from "@/platform/version";
import {
  callsOf,
  clearUpdater,
  createWrapper,
  type IPC,
  mockLatestCore,
  mockUpdater,
  requestedLatestCore,
} from "@/platform/version/testutil";
import { awaitGranted, createTestClientWithGrants } from "@/testutil";

const client = createTestClient();

const createInstallation = (
  updateBlocks: installation.UpdateBlock[],
  refusedVersion?: string,
): installation.Info =>
  installation.infoZ.parse({
    state: {
      version: "1.5.0",
      data: "/var/lib/synnax",
      phase: "running",
      step: "serve",
      process: 412,
      started: 1n,
      updated: 1n,
      addresses: [],
      activities: [],
    },
    updateBlocks,
    refusedVersion,
  });

/** Renders a Provider for a Core at coreVersion and returns its notifications. */
const renderNotifications = async (
  granted: boolean,
  coreVersion = "1.5.0",
): Promise<{ current: Status.NotificationSpec[] }> => {
  const user = granted
    ? await createTestClientWithGrants(client, { update: [installation.RESOURCE_ID] })
    : null;
  // The first check then has the grant, so the Provider checks only once.
  if (user != null) await awaitGranted(user, installation.RESOURCE_ID, "update");
  const { result } = renderHook(() => Status.useNotifications().statuses, {
    wrapper: await createWrapper({ client: user, coreVersion }),
  });
  return result;
};

describe("version Core notice", () => {
  let ipc: IPC;
  beforeEach(() => {
    ipc = mockUpdater();
  });

  afterEach(async () => {
    await clearUpdater();
    vi.restoreAllMocks();
  });

  it("should tell a user with the grant about a newer Core", async () => {
    mockLatestCore("1.6.0");
    const notifications = await renderNotifications(true);
    await waitFor(() =>
      expect(notifications.current).toContainEqual(
        expect.objectContaining({
          name: "Core",
          message: "Version v1.6.0 available",
          description:
            "Run `synnax update 1.6.0` as an administrator on the computer that runs the Core. In Docker, or if the command fails, follow the update guide at https://docs.synnaxlabs.com/reference/enterprise/upgrade.",
        }),
      ),
    );
  });

  it.each<[string, installation.Info, string, string]>([
    [
      "the Console can update the Core",
      createInstallation([]),
      Version.CORE_UPDATE_KEY_PREFIX,
      "Install it on the Core page in Settings.",
    ],
    [
      "the Core refuses the version",
      createInstallation([], "1.6.0"),
      Version.CORE_REFUSED_KEY_PREFIX,
      "An update to this version failed. See the Core page in Settings.",
    ],
    [
      "the Core refuses the version, and the Console cannot update it",
      createInstallation(["setting_off"], "1.6.0"),
      Version.CORE_REFUSED_KEY_PREFIX,
      "An update to this version failed. See the Core page in Settings.",
    ],
  ])("should lead to the Core page when %s", async (_, info, prefix, description) => {
    mockLatestCore("1.6.0");
    const user = await createTestClientWithGrants(client, {
      update: [installation.RESOURCE_ID],
    });
    await awaitGranted(user, installation.RESOURCE_ID, "update");
    const retrieve = vi.spyOn(user.installation, "retrieve");
    retrieve.mockResolvedValue(info);
    const { result } = renderHook(() => Status.useNotifications().statuses, {
      wrapper: await createWrapper({ client: user }),
    });
    await waitFor(() =>
      expect(result.current).toContainEqual(
        expect.objectContaining({
          key: `${prefix}-1.6.0`,
          message: "Version v1.6.0 available",
          description,
        }),
      ),
    );
  });

  it.each<[string, () => Promise<installation.Info | null>]>([
    ["is blocked", async () => createInstallation(["setting_off"])],
    [
      "is blocked after another one failed",
      async () => createInstallation(["setting_off"], "1.5.9"),
    ],
    [
      "fails to answer",
      async () => {
        throw new Error("no answer");
      },
    ],
  ])("should keep the command when the update %s", async (_, retrieve) => {
    mockLatestCore("1.6.0");
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const user = await createTestClientWithGrants(client, {
      update: [installation.RESOURCE_ID],
    });
    await awaitGranted(user, installation.RESOURCE_ID, "update");
    vi.spyOn(user.installation, "retrieve").mockImplementation(retrieve);
    const { result } = renderHook(() => Status.useNotifications().statuses, {
      wrapper: await createWrapper({ client: user }),
    });
    await waitFor(() =>
      expect(result.current).toContainEqual(
        expect.objectContaining({
          key: "coreUpdate-1.6.0",
          description: expect.stringContaining("`synnax update 1.6.0`"),
        }),
      ),
    );
  });

  it("should not check for a user without the grant", async () => {
    const fetch = mockLatestCore("1.6.0");
    const notifications = await renderNotifications(false);
    // The Provider checks for a Console update after the Core notice had its chance.
    await waitFor(() => expect(callsOf(ipc, "updater_check")).toHaveLength(1));
    await act(async () => {});
    expect(requestedLatestCore(fetch)).toBe(false);
    expect(notifications.current).toEqual([]);
  });

  it("should not check for a dev Core", async () => {
    const fetch = mockLatestCore("1.6.0");
    const notifications = await renderNotifications(true, "0.0.1");
    await waitFor(() => expect(callsOf(ipc, "updater_check")).toHaveLength(1));
    await act(async () => {});
    expect(requestedLatestCore(fetch)).toBe(false);
    expect(notifications.current).toEqual([]);
  });

  it("should say nothing when the Core is the newest release", async () => {
    const fetch = mockLatestCore("1.5.0");
    const notifications = await renderNotifications(true);
    await waitFor(() => expect(requestedLatestCore(fetch)).toBe(true));
    await act(async () => {});
    expect(notifications.current).toEqual([]);
  });

  it("should say nothing when the docs site cannot be reached", async () => {
    const fetch = mockLatestCore(new Error("offline"));
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const notifications = await renderNotifications(true);
    await waitFor(() => expect(warn).toHaveBeenCalledWith(new Error("offline")));
    expect(requestedLatestCore(fetch)).toBe(true);
    expect(notifications.current).toEqual([]);
  });

  it("should say nothing when the docs site sends an invalid version", async () => {
    mockLatestCore("1.6");
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const notifications = await renderNotifications(true);
    await waitFor(() => expect(warn).toHaveBeenCalledWith(expect.any(z.ZodError)));
    expect(notifications.current).toEqual([]);
  });
});
