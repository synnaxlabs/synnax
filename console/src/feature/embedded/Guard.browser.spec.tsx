// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth, TimeSpan, TimeStamp } from "@synnaxlabs/client";
import { testClientParams } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { scheduler, sleep } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Embedded } from "@/feature/embedded";
import {
  clearSupervisor,
  createDesktopUser,
  createDesktopWrapper,
  createDiscoveryFile,
  createScriptClient,
  deleteKeysCreatedByTest,
  mockSupervisor,
  retrieveKeyIDs,
} from "@/feature/embedded/testutil";
import { Session } from "@/session";
import { CaptureStatuses } from "@/testutil";

const { port } = testClientParams();

const { client, live } = await createDesktopUser();

const renderGuard = async (): ReturnType<typeof createDesktopWrapper> => {
  const result = await createDesktopWrapper();
  render(
    <Embedded.Guard>
      <span>workspace</span>
    </Embedded.Guard>,
    { wrapper: result.wrapper },
  );
  return result;
};

describe("Embedded.Guard", () => {
  afterEach(clearSupervisor);

  it("should hold the workspace back until the Core runs", async () => {
    const { emitStatus } = mockSupervisor(() => ({ state: "starting" }));
    await renderGuard();
    expect(await screen.findByText("Starting Synnax...")).toBeTruthy();
    expect(screen.queryByText("workspace")).toBeNull();
    await emitStatus(live);
    expect(await screen.findByText("workspace")).toBeTruthy();
  });

  it("should select the embedded Core and keep its password out of the store", async () => {
    mockSupervisor(() => live);
    const { store } = await renderGuard();
    await waitFor(() =>
      expect(Session.Core.selectSelectedKey(store.getState())).toBe(
        Session.Core.EMBEDDED_KEY,
      ),
    );
    const core = Session.Core.selectSelected(store.getState());
    expect(core?.port).toBe(Number(port));
    expect(core?.password).toBe("");
    expect(await screen.findByText("workspace")).toBeTruthy();
  });

  it("should leave the workspace mounted while the Core restarts", async () => {
    const { emitStatus } = mockSupervisor(() => live);
    await renderGuard();
    expect(await screen.findByText("workspace")).toBeTruthy();
    await emitStatus({ state: "restarting" });
    expect(screen.getByText("workspace")).toBeTruthy();
  });

  it("should replace the workspace when the Core stays down", async () => {
    const { commands, emitStatus } = mockSupervisor(() => live);
    await renderGuard();
    expect(await screen.findByText("workspace")).toBeTruthy();
    await emitStatus({ state: "failed", reason: "crashed", message: "exited with 3" });
    expect(await screen.findByText("Synnax stopped unexpectedly")).toBeTruthy();
    expect(screen.queryByText("workspace")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Restart" }));
    await waitFor(() => expect(commands).toHaveBeenCalledWith("supervisor_restart"));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Diagnostics" }));
    });
    expect(await screen.findByText("Stopped unexpectedly")).toBeTruthy();
  });
});

describe("Embedded.Guard stops and waits", () => {
  afterEach(clearSupervisor);

  it("should replace the workspace while the Core stops for an exit", async () => {
    const { emitStatus } = mockSupervisor(() => live);
    await renderGuard();
    expect(await screen.findByText("workspace")).toBeTruthy();
    await emitStatus({ state: "exiting" });
    expect(await screen.findByText("Stopping Synnax...")).toBeTruthy();
    expect(screen.queryByText("workspace")).toBeNull();
  });

  it("should keep the workspace while the Core stops for an update", async () => {
    const { emitStatus } = mockSupervisor(() => live);
    await renderGuard();
    expect(await screen.findByText("workspace")).toBeTruthy();
    for (const state of ["stopping", "stopped"] as const) {
      await emitStatus({ state });
      expect(screen.getByText("workspace")).toBeTruthy();
      expect(screen.queryByText("Stopping Synnax...")).toBeNull();
    }
  });

  it("should wait for the Core of the last session to free the data", async () => {
    const { emitStatus } = mockSupervisor(() => ({ state: "starting" }));
    await renderGuard();
    await emitStatus({ state: "waiting" });
    expect(await screen.findByText("Waiting for Synnax to stop...")).toBeTruthy();
    await emitStatus(live);
    expect(await screen.findByText("workspace")).toBeTruthy();
  });

  it("should name the data folder when it stays in use", async () => {
    const { commands, emitStatus } = mockSupervisor(() => ({ state: "waiting" }));
    await renderGuard();
    await emitStatus({
      state: "failed",
      reason: "locked",
      message: "the data directory stayed locked for 60s",
    });
    expect(await screen.findByText("Data folder in use")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Restart" }));
    await waitFor(() => expect(commands).toHaveBeenCalledWith("supervisor_restart"));
  });
});

describe("Embedded.Guard API key for scripts", () => {
  afterEach(clearSupervisor);

  it("should save an API key that logs in as the user of the workspace", async () => {
    await deleteKeysCreatedByTest(client);
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no API key saved");
      return file.apiKey;
    });
    const script = createScriptClient(apiKey);
    await script.auth.sessions.retrieve();
    expect(script.auth.subject).toEqual(client.auth.subject);
  });

  it("should keep a saved key that the Core accepts", async () => {
    await deleteKeysCreatedByTest(client);
    const { token } = await client.auth.apiKeys.create({ name: "saved" });
    const keys = (await client.auth.apiKeys.retrieve()).length;
    const { file, handlers } = createDiscoveryFile(token);
    const { commands } = mockSupervisor(() => live, handlers);
    await renderGuard();
    await waitFor(() =>
      expect(commands).toHaveBeenCalledWith("supervisor_save_api_key"),
    );
    expect(file.apiKey).toBe(token);
    expect(await client.auth.apiKeys.retrieve()).toHaveLength(keys);
  });

  it("should delete the new key when the save fails", async () => {
    await deleteKeysCreatedByTest(client);
    const before = await retrieveKeyIDs(client);
    const { handlers } = createDiscoveryFile();
    const { commands } = mockSupervisor(() => live, {
      ...handlers,
      supervisor_save_api_key: () => {
        throw new Error("disk full");
      },
    });
    await renderGuard();
    await waitFor(() =>
      expect(commands).toHaveBeenCalledWith("supervisor_save_api_key"),
    );
    await expect.poll(async () => await retrieveKeyIDs(client)).toEqual(before);
  });

  it("should use the key that another window saved first", async () => {
    await deleteKeysCreatedByTest(client);
    const { token: other } = await client.auth.apiKeys.create({ name: "other window" });
    const before = await retrieveKeyIDs(client);
    const { file, handlers } = createDiscoveryFile(null, (f) => {
      f.apiKey ??= other;
    });
    mockSupervisor(() => live, handlers);
    await renderGuard();
    await waitFor(() => expect(file.apiKey).toBe(other));
    await expect.poll(async () => await retrieveKeyIDs(client)).toEqual(before);
  });

  it("should replace a saved key that the Core no longer accepts", async () => {
    await deleteKeysCreatedByTest(client);
    const { token, key } = await client.auth.apiKeys.create({ name: "deleted" });
    await client.auth.apiKeys.delete(key.key);
    const { file, handlers } = createDiscoveryFile(token);
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null || file.apiKey === token)
        throw new Error("saved key not replaced");
      return file.apiKey;
    });
    await createScriptClient(apiKey).auth.sessions.retrieve();
  });

  it("should replace and delete a saved key that has expired", async () => {
    await deleteKeysCreatedByTest(client);
    const { token, key } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expires: TimeStamp.now().add(TimeSpan.milliseconds(500)),
    });
    await sleep.sleep(TimeSpan.seconds(1));
    const { file, handlers } = createDiscoveryFile(token);
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null || file.apiKey === token)
        throw new Error("saved key not replaced");
      return file.apiKey;
    });
    await expect.poll(async () => await retrieveKeyIDs(client)).not.toContain(key.key);
    await createScriptClient(apiKey).auth.sessions.retrieve();
  });

  it("should save a key that lives as long as the Core allows", async () => {
    await deleteKeysCreatedByTest(client);
    const limit = vi.spyOn(auth.Client.prototype, "retrieveAPIKeyLifetime");
    onTestFinished(() => limit.mockRestore());
    limit.mockResolvedValue({
      max: TimeSpan.days(7),
      skew: TimeSpan.ZERO,
      uncertainty: TimeSpan.ZERO,
    });
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    const before = TimeStamp.now();
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no key saved");
      return file.apiKey;
    });
    const saved = (await client.auth.apiKeys.retrieve()).find(
      (k) => k.key === auth.apiKey.keyOf(apiKey),
    );
    expect(Math.round(before.span(saved?.expires ?? before).days)).toBe(7);
  });

  it("should save a new key before the saved one expires and keep the old one", async () => {
    await deleteKeysCreatedByTest(client);
    const limit = vi.spyOn(auth.Client.prototype, "retrieveAPIKeyLifetime");
    onTestFinished(() => limit.mockRestore());
    // The renewal comes halfway, 5 s in, so the first key still works after it.
    limit.mockResolvedValue({
      max: TimeSpan.seconds(10),
      skew: TimeSpan.ZERO,
      uncertainty: TimeSpan.ZERO,
    });
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const first = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no key saved");
      return file.apiKey;
    });
    await waitFor(
      () => {
        if (file.apiKey === first) throw new Error("key not renewed");
      },
      { timeout: 15_000 },
    );
    await createScriptClient(file.apiKey ?? "").auth.sessions.retrieve();
    await createScriptClient(first).auth.sessions.retrieve();
  });

  it("should save a new key when the window wakes past the renewal", async () => {
    await deleteKeysCreatedByTest(client);
    const limit = vi.spyOn(auth.Client.prototype, "retrieveAPIKeyLifetime");
    onTestFinished(() => limit.mockRestore());
    limit.mockResolvedValue({
      max: TimeSpan.hours(1),
      skew: TimeSpan.ZERO,
      uncertainty: TimeSpan.ZERO,
    });
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const first = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no key saved");
      return file.apiKey;
    });
    // A computer that slept past the renewal: the timer has not fired.
    const real = TimeStamp.now.bind(TimeStamp);
    const now = vi
      .spyOn(TimeStamp, "now")
      .mockImplementation(() => real().add(TimeSpan.minutes(55)));
    onTestFinished(() => now.mockRestore());
    fireEvent.focus(window);
    await waitFor(() => {
      if (file.apiKey === first) throw new Error("key not renewed on wake");
    });
  });

  it("should delete the expired keys for scripts", async () => {
    await deleteKeysCreatedByTest(client);
    const { key } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expires: TimeStamp.now().add(TimeSpan.milliseconds(500)),
    });
    await sleep.sleep(TimeSpan.seconds(1));
    const { handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    await expect.poll(async () => await retrieveKeyIDs(client)).not.toContain(key.key);
  });

  it("should report a failed key save once and retry with backoff", async () => {
    await deleteKeysCreatedByTest(client);
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const limit = vi.spyOn(auth.Client.prototype, "retrieveAPIKeyLifetime");
    onTestFinished(() => limit.mockRestore());
    limit
      .mockRejectedValueOnce(new Error("Core restarted"))
      .mockRejectedValueOnce(new Error("Core restarted"));
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    let statuses: Status.NotificationSpec[] = [];
    const { wrapper } = await createDesktopWrapper();
    render(
      <>
        <Embedded.Guard>
          <span>workspace</span>
        </Embedded.Guard>
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    const failures = (): number =>
      statuses.filter((s) => s.message === "Failed to save API key for scripts").length;
    await waitFor(() => expect(failures()).toBe(1));
    expect(limit).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(10).milliseconds);
    });
    await waitFor(() => expect(limit).toHaveBeenCalledTimes(2));
    expect(failures()).toBe(1);
    // The second retry waits twice as long as the first.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(10).milliseconds);
    });
    expect(limit).toHaveBeenCalledTimes(2);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(10).milliseconds);
    });
    await waitFor(() => expect(file.apiKey).not.toBeNull());
    expect(failures()).toBe(1);
  });

  it("should revoke a Desktop 1.1 key and save a new one in its place", async () => {
    await deleteKeysCreatedByTest(client);
    const { token, key } = await client.auth.apiKeys.create({ name: "desktop 1.1" });
    const { file, handlers } = createDiscoveryFile();
    file.legacy = token;
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no key saved");
      return file.apiKey;
    });
    expect(apiKey).not.toBe(token);
    expect(file.legacy).toBeNull();
    await expect.poll(async () => await retrieveKeyIDs(client)).not.toContain(key.key);
    await createScriptClient(apiKey).auth.sessions.retrieve();
  });

  it("should keep a Desktop 1.1 key in the file when its revoke fails", async () => {
    await deleteKeysCreatedByTest(client);
    const { token, key } = await client.auth.apiKeys.create({ name: "desktop 1.1" });
    const { file, handlers } = createDiscoveryFile();
    file.legacy = token;
    const deleteKeys = vi
      .spyOn(auth.apiKey.Client.prototype, "delete")
      .mockRejectedValueOnce(new Error("Core restarted"));
    const { commands } = mockSupervisor(() => live, handlers);
    await renderGuard();
    await waitFor(() => expect(deleteKeys).toHaveBeenCalled());
    const revoke = deleteKeys.mock.results[0].value;
    deleteKeys.mockRestore();
    // The forget would run right after the revoke settles, so wait for both to settle.
    await expect(revoke).rejects.toThrow("Core restarted");
    await scheduler.nextTask();
    expect(commands).not.toHaveBeenCalledWith("supervisor_forget_legacy_api_key");
    expect(commands).not.toHaveBeenCalledWith("supervisor_save_api_key");
    expect(file.legacy).toBe(token);
    await client.auth.apiKeys.delete(key.key);
  });

  it("should replace a saved key that is not an API key", async () => {
    await deleteKeysCreatedByTest(client);
    const { file, handlers } = createDiscoveryFile("edited by hand");
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null || file.apiKey === "edited by hand")
        throw new Error("saved key not replaced");
      return file.apiKey;
    });
    await createScriptClient(apiKey).auth.sessions.retrieve();
  });
});
