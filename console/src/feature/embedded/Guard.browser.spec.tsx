// Copyright 2027 Synnax Labs, Inc.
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
import { scheduler, sleep, type timer } from "@synnaxlabs/x";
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

const renderGuard = async (
  props: Omit<Embedded.GuardProps, "children"> = {},
): ReturnType<typeof createDesktopWrapper> => {
  const result = await createDesktopWrapper();
  render(
    <Embedded.Guard {...props}>
      <span>workspace</span>
    </Embedded.Guard>,
    { wrapper: result.wrapper },
  );
  return result;
};

interface ManualTimer {
  span: TimeSpan;
  /** Expires the timer, unless it was cancelled. */
  expire: () => void;
}

/** Starts timers that expire only when a spec expires them. */
const createManualTimer = (): { start: timer.Start; timers: ManualTimer[] } => {
  const timers: ManualTimer[] = [];
  const start: timer.Start = (span) => {
    const { promise, resolve } = Promise.withResolvers<void>();
    let cancelled = false;
    timers.push({
      span: new TimeSpan(span),
      expire: () => {
        if (!cancelled) resolve();
      },
    });
    return {
      expired: promise,
      cancel: () => {
        cancelled = true;
      },
    };
  };
  return { start, timers };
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
      expect(Session.Core.selectSelected(store.getState())?.key).toBe(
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

describe("Embedded.Guard FIPS module", () => {
  afterEach(clearSupervisor);

  const renderWithModule = async (failure: string | null) => {
    const { commands } = mockSupervisor(() => live, {
      supervisor_module_failure: () => failure,
    });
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
    expect(await screen.findByText("workspace")).toBeTruthy();
    await waitFor(() =>
      expect(commands).toHaveBeenCalledWith("supervisor_module_failure"),
    );
    return () => statuses.filter((s) => s.message === "FIPS module not loaded");
  };

  it("should open the workspace and warn when the module did not load", async () => {
    const warnings = await renderWithModule("The Console cannot write to /fips.");
    await waitFor(() => expect(warnings()).toHaveLength(1));
    expect(warnings()[0]).toMatchObject({
      variant: "warning",
      description:
        "Synnax works, but it cannot update until the module loads. It failed with this error: The Console cannot write to /fips. Restart Synnax after you fix it.",
    });
    expect(screen.getByText("workspace")).toBeTruthy();
  });

  it("should report a check of the module that fails", async () => {
    mockSupervisor(() => live, {
      supervisor_module_failure: () => {
        throw new Error("no answer");
      },
    });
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
    await waitFor(() =>
      expect(statuses.map((s) => s.message)).toContain("Failed to check FIPS module"),
    );
    expect(screen.getByText("workspace")).toBeTruthy();
  });

  it("should not warn when the module loaded", async () => {
    const warnings = await renderWithModule(null);
    await act(async () => await Promise.resolve());
    expect(warnings()).toHaveLength(0);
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
      expiry: { type: "lifetime", value: TimeSpan.milliseconds(500) },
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
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    const apiKey = await waitFor(() => {
      if (file.apiKey == null) throw new Error("no key saved");
      return file.apiKey;
    });
    const saved = (await client.auth.apiKeys.retrieve()).find(
      (k) => k.key === auth.apiKey.keyOf(apiKey),
    );
    expect(saved?.expires.equals(TimeStamp.MAX)).toBe(true);
  });

  it("should save a new key before the saved one expires and keep the old one", async () => {
    await deleteKeysCreatedByTest(client);
    // The renewal comes halfway, 5 s in, so the first key still works after it.
    const { token: first } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expiry: { type: "lifetime", value: TimeSpan.seconds(10) },
    });
    const { file, handlers } = createDiscoveryFile(first);
    mockSupervisor(() => live, handlers);
    await renderGuard();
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
    const { token: first } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expiry: { type: "lifetime", value: TimeSpan.hours(1) },
    });
    // The Guard saves the key again once it checks it, before the clock jumps.
    let checked = false;
    const { file, handlers } = createDiscoveryFile(first, () => {
      checked = true;
    });
    mockSupervisor(() => live, handlers);
    let slept = TimeSpan.ZERO;
    await renderGuard({ clock: () => TimeStamp.now().add(slept) });
    await waitFor(() => expect(checked).toBe(true));
    // A computer that slept past the renewal: the timer has not fired.
    slept = TimeSpan.minutes(55);
    fireEvent.focus(window);
    await waitFor(() => {
      if (file.apiKey === first) throw new Error("key not renewed on wake");
    });
  });

  it("should check the key once when a wake and the renewal timer come together", async () => {
    await deleteKeysCreatedByTest(client);
    const { token: first } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expiry: { type: "lifetime", value: TimeSpan.hours(1) },
    });
    const { file, handlers } = createDiscoveryFile(first);
    const { commands } = mockSupervisor(() => live, handlers);
    const { start, timers } = createManualTimer();
    let slept = TimeSpan.ZERO;
    await renderGuard({ clock: () => TimeStamp.now().add(slept), timer: start });
    await waitFor(() => expect(timers).toHaveLength(1));
    const reads = (): number =>
      commands.mock.calls.filter(([cmd]) => cmd === "supervisor_legacy_api_key").length;
    const before = reads();
    // A computer that slept past the renewal fires the timer as the window gets focus.
    slept = TimeSpan.minutes(55);
    act(() => timers[0].expire());
    fireEvent.focus(window);
    await waitFor(() => {
      if (file.apiKey === first) throw new Error("key not renewed");
    });
    expect(reads() - before).toBe(1);
  });

  it("should delete the expired keys for scripts", async () => {
    await deleteKeysCreatedByTest(client);
    const { key } = await client.auth.apiKeys.create({
      name: "Scripts on this computer",
      expiry: { type: "lifetime", value: TimeSpan.milliseconds(500) },
    });
    await sleep.sleep(TimeSpan.seconds(1));
    const { handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    await renderGuard();
    await expect.poll(async () => await retrieveKeyIDs(client)).not.toContain(key.key);
  });

  it("should report a failed key save once and retry with backoff", async () => {
    await deleteKeysCreatedByTest(client);
    const retrieve = vi.spyOn(auth.apiKey.Client.prototype, "retrieve");
    onTestFinished(() => retrieve.mockRestore());
    retrieve
      .mockRejectedValueOnce(new Error("Core restarted"))
      .mockRejectedValueOnce(new Error("Core restarted"));
    const { file, handlers } = createDiscoveryFile();
    mockSupervisor(() => live, handlers);
    const { start, timers } = createManualTimer();
    let statuses: Status.NotificationSpec[] = [];
    const { wrapper } = await createDesktopWrapper();
    render(
      <>
        <Embedded.Guard timer={start}>
          <span>workspace</span>
        </Embedded.Guard>
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </>,
      { wrapper },
    );
    const failures = (): number =>
      statuses.filter((s) => s.message === "Failed to save API key for scripts").length;
    await waitFor(() => expect(failures()).toBe(1));
    expect(retrieve).toHaveBeenCalledTimes(1);
    expect(timers.map((t) => t.span.seconds)).toEqual([10]);
    act(() => timers[0].expire());
    await waitFor(() => expect(retrieve).toHaveBeenCalledTimes(2));
    // The second retry waits twice as long as the first.
    await waitFor(() => expect(timers.map((t) => t.span.seconds)).toEqual([10, 20]));
    expect(failures()).toBe(1);
    act(() => timers[1].expire());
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
