// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type auth,
  InvalidCredentialsError,
  rack,
  type resource,
  type Synnax,
  TimeSpan,
  TimeStamp,
  user,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestClientWithRole,
  createTestUser,
  TEST_USER_PASSWORD,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uuid } from "@synnaxlabs/x";
import { expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { answerMethods } from "@/platform/core/testutil";
import { Credential } from "@/platform/credential";
import {
  findButton,
  findDismissButton,
  openModal,
  pressEnterIn,
  pressEscape,
  pressSubmit,
  renderModalOpener,
} from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  CaptureStatuses,
  clickAndSettle,
  createTestClientWithGrants,
  getIconButton,
  getIconButtons,
  openContextMenu,
  queryIconButton,
} from "@/testutil";

// Fields render once the caller's permissions load, so wait for them.
const type = async (label: string, value: string): Promise<void> => {
  fireEvent.change(await screen.findByLabelText(new RegExp(`^${label}`)), {
    target: { value },
  });
};

// Fills and submits the create modal over the dialog. Create waits for the expiry
// choices, which show once the Core's key lifetime limit loads.
const createKey = async (name: string): Promise<void> => {
  fireEvent.click(await screen.findByText("Create key"));
  await type("Key name", name);
  await screen.findByText("Custom");
  fireEvent.click(findButton("Create"));
};

// Formats a local time the way the date editor reads it: "YYYY-MM-DD HH:MM:SS".
const localTime = (d: Date): string => {
  const pad = (n: number): string => String(n).padStart(2, "0");
  return (
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ` +
    `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  );
};

// Types an instant into the custom expiry date and commits it.
const setExpiryDate = async (value: string): Promise<void> => {
  fireEvent.click(await screen.findByLabelText("Expiry date"));
  // The open editor holds the instant as "YYYY-MM-DD HH:MM...".
  const field = await screen.findByDisplayValue(/^\d{4}-\d{2}-\d{2} /);
  fireEvent.change(field, { target: { value } });
  fireEvent.keyDown(field, { key: "Enter" });
};

interface TestClock {
  /** The clock that the modals read. */
  now: () => TimeStamp;
  /** Moves the clock forward and runs the timers that the move makes due. */
  advance: (span: TimeSpan) => Promise<void>;
}

// A clock that starts at the real time and moves only when a spec advances it. Timers
// stay fake for the rest of the spec, so a label changes the moment its time comes.
const createTestClock = (): TestClock => {
  const start = TimeStamp.now();
  let offset = TimeSpan.ZERO;
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
  onTestFinished(() => {
    vi.useRealTimers();
  });
  return {
    now: () => start.add(offset),
    advance: async (span) => {
      offset = offset.add(span);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(span.milliseconds);
      });
    },
  };
};

const expectPassword = async (username: string, password: string): Promise<void> => {
  await expect
    .poll(async () => {
      try {
        await createTestClientAs(username, password).auth.sessions.retrieve();
        return true;
      } catch {
        return false;
      }
    })
    .toBe(true);
};

// The stub answers invites and accepts OIDC, and each invite create waits for the
// release.
const holdInviteCreate = (subject: user.Key) => {
  const real = globalThis.fetch;
  const held = Promise.withResolvers<void>();
  const released = Promise.withResolvers<void>();
  const json = (body: unknown): Response =>
    new Response(JSON.stringify(body), {
      headers: { "Content-Type": "application/json" },
    });
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    if (url.endsWith("/auth/methods"))
      return json({ methods: ["password", "api_key", "oidc"], providers: [] });
    if (url.endsWith("/auth/oidc/invite/retrieve")) return json({ invites: [] });
    if (url.endsWith("/auth/oidc/invite/create")) {
      held.resolve();
      await released.promise;
      const key = crypto.randomUUID();
      return json({ token: `syi_${key}`, invite: { key, user: subject, expiry: 1 } });
    }
    return await real(input, init);
  });
  onTestFinished(() => spy.mockRestore());
  return { held: held.promise, release: () => released.resolve() };
};

describe("useModal", () => {
  it("should create a key, show it once, list it, and delete it", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    const name = uniqueName("key");
    await createKey(name);
    await screen.findByText(`Copy the key for ${name}`);
    expect(screen.getByText(/^syk_/)).toBeTruthy();
    const [created] = await client.auth.apiKeys.retrieve([id]);
    expect(created.name).toEqual(name);
    fireEvent.click(findButton("Done"));
    await waitFor(() => expect(screen.queryByText(/^syk_/)).toBeNull());
    await openContextMenu(name);
    await clickAndSettle("Delete");
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await screen.findByText("No API keys");
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(0);
  });

  it("should reset every credential of another user after confirming", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const username = uniqueName("user");
    const { user: subject } = await createTestUser(client, { role, username });
    const id = user.resourceID(subject.key);
    const name = uniqueName("key");
    await client.auth.apiKeys.create({ subject: id, name });
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText(name);
    await type("Password after the reset", "the-password-after");
    fireEvent.click(findButton("Reset sign-in"));
    await screen.findByText("Reset the sign-in of this user?");
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(1);
    fireEvent.click(findButton("Reset"));
    await screen.findByText("Successfully reset sign-in");
    await screen.findByText("No API keys");
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(0);
    await expectPassword(username, "the-password-after");
  });

  it("should ask for a password once the user got one", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    await waitFor(() => findButton("Reset sign-in"));
    expect(screen.queryByLabelText(/^Password after the reset/)).toBeNull();
    const username = uniqueName("user");
    await client.auth.passwords.create({
      subject: id,
      username,
      password: TEST_USER_PASSWORD,
    });
    fireEvent.click(findButton("Reset sign-in"));
    await screen.findByText("Reset the sign-in of this user?");
    fireEvent.click(findButton("Reset"));
    await type("Password after the reset", "the-password-after");
    await expectPassword(username, TEST_USER_PASSWORD);
  });

  it("should reset a user with no password", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    const name = uniqueName("key");
    await client.auth.apiKeys.create({ subject: id, name });
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText(name);
    await waitFor(() => findButton("Reset sign-in"));
    expect(screen.queryByLabelText(/^Password after the reset/)).toBeNull();
    fireEvent.click(findButton("Reset sign-in"));
    await screen.findByText("Reset the sign-in of this user?");
    fireEvent.click(findButton("Reset"));
    await screen.findByText("Successfully reset sign-in");
    await screen.findByText("No API keys");
    expect(await client.auth.passwords.retrieve({ subjects: [id] })).toHaveLength(0);
    // a second reset removes the message of the first one before the confirm
    fireEvent.click(findButton("Reset sign-in"));
    await screen.findByText("Reset the sign-in of this user?");
    expect(screen.queryByText("Successfully reset sign-in")).toBeNull();
  });

  it("should offer no reset to a caller who may not delete the user", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    const caller = await createTestClientWithGrants(client, {
      retrieve: [id],
      update: [id],
    });
    await openModal(Credential.useModal, { client: caller, params: { subject: id } });
    // the username shows once the password and the caller's permissions load
    await screen.findByLabelText(/^Username/);
    await expectAlways(() => expect(screen.queryByText("Reset sign-in")).toBeNull());
  });

  it("should not offer a reset of the logged-in user", async () => {
    const client = createTestClient();
    await client.auth.sessions.retrieve();
    const { subject } = client.auth;
    if (subject == null) throw new Error("not logged in");
    await openModal(Credential.useModal, { client, params: { subject } });
    // the username shows once the password and the caller's permissions load
    await screen.findByLabelText(/^Username/);
    await expectAlways(() => expect(screen.queryByText("Reset sign-in")).toBeNull());
  });

  it("should expire a new key in 90 days unless the user picks another", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    await createKey(uniqueName("key"));
    await screen.findByText(/^syk_/);
    const [created] = await client.auth.apiKeys.retrieve([id]);
    expect(created.expires.equals(created.created.add(TimeSpan.days(90)))).toBe(true);
    fireEvent.click(findButton("Done"));
    await screen.findByText("in 90 days");
  });

  it("should start a custom expiry from the clock that the dialog reads", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    // The dialog holds a custom date as a number, exact only to whole seconds.
    const now = TimeStamp.now().add(TimeSpan.days(10)).truncate(TimeSpan.SECOND);
    await openModal(Credential.useModal, {
      client,
      params: { subject: id },
      clock: () => now,
    });
    await screen.findByText("No API keys");
    fireEvent.click(await screen.findByText("Create key"));
    await type("Key name", uniqueName("key"));
    fireEvent.click(await screen.findByText("Custom"));
    fireEvent.click(findButton("Create"));
    await screen.findByText(/^syk_/);
    const [created] = await client.auth.apiKeys.retrieve([id]);
    expect(created.expires.equals(now.add(TimeSpan.days(90)))).toBe(true);
  });

  describe("with a maximum key lifetime", () => {
    // Opens the create dialog against a Core that reports maxLifetime.
    const openCreate = async (maxLifetime: TimeSpan, clock?: () => TimeStamp) => {
      const client = createTestClient();
      vi.spyOn(client.auth.apiKeys, "retrieveMaxLifetime").mockResolvedValue(
        maxLifetime,
      );
      const { key: role } = await createEmptyRole(client);
      const subject = await client.users.create({ name: uniqueName("user"), role });
      const id = user.resourceID(subject.key);
      await openModal(Credential.useModal, { client, params: { subject: id }, clock });
      await screen.findByText("No API keys");
      fireEvent.click(await screen.findByText("Create key"));
      await type("Key name", uniqueName("key"));
      // Every limit allows a custom date, so it shows once the limit loads.
      await screen.findByText("Custom");
      return { client, id };
    };

    // Creates the key and returns the expiry the dialog sent.
    const create = async (client: Synnax): Promise<auth.apiKey.New["expiry"]> => {
      const sent = vi.spyOn(client.auth.apiKeys, "create");
      fireEvent.click(findButton("Create"));
      await screen.findByText(/^syk_/);
      return sent.mock.calls[0][0].expiry;
    };

    it("should offer the longest key and keep the 90 day default when it fits", async () => {
      const { client } = await openCreate(TimeSpan.days(400));
      await screen.findByText("1 year");
      await screen.findByText("As long as allowed");
      expect(screen.queryByText("No expiry")).toBeNull();
      expect(await create(client)).toEqual({
        type: "lifetime",
        value: TimeSpan.days(90),
      });
    });

    it("should preselect the longest preset that fits", async () => {
      const { client } = await openCreate(TimeSpan.days(60));
      await screen.findByText("30 days");
      expect(screen.queryByText("90 days")).toBeNull();
      expect(screen.queryByText("1 year")).toBeNull();
      expect(await create(client)).toEqual({
        type: "lifetime",
        value: TimeSpan.days(30),
      });
    });

    it("should send a preset at the limit as its lifetime", async () => {
      const { client } = await openCreate(TimeSpan.days(30));
      await screen.findByText("30 days");
      expect(await create(client)).toEqual({
        type: "lifetime",
        value: TimeSpan.days(30),
      });
    });

    it("should preselect the longest key when no preset fits", async () => {
      const { client } = await openCreate(TimeSpan.days(7));
      await screen.findByText("The key works for 7d, the longest that the Core allows");
      expect(screen.queryByText("30 days")).toBeNull();
      expect(await create(client)).toEqual({ type: "longest" });
    });

    it("should send a custom date as a time", async () => {
      const { client } = await openCreate(TimeSpan.days(7));
      fireEvent.click(await screen.findByText("Custom"));
      const at = TimeStamp.now().add(TimeSpan.days(6));
      await setExpiryDate(localTime(at.date()));
      const expiry = await create(client);
      expect(expiry).toMatchObject({ type: "at" });
    });

    it("should preselect a custom date an hour short of the limit", async () => {
      const now = TimeStamp.now().truncate(TimeSpan.SECOND);
      const { client } = await openCreate(TimeSpan.days(7), () => now);
      fireEvent.click(await screen.findByText("Custom"));
      expect(await create(client)).toEqual({
        type: "at",
        value: now.add(TimeSpan.days(7)).sub(TimeSpan.HOUR),
      });
    });

    it("should refuse a custom date past the limit", async () => {
      await openCreate(TimeSpan.days(7));
      fireEvent.click(await screen.findByText("Custom"));
      await setExpiryDate(localTime(TimeStamp.now().add(TimeSpan.days(8)).date()));
      await screen.findByText("Expiry must be at most 7d from now");
    });
  });

  it("should show why it cannot read the key lifetime limit", async () => {
    const client = createTestClient();
    vi.spyOn(client.auth.apiKeys, "retrieveMaxLifetime").mockRejectedValue(
      new Error("Core restarted"),
    );
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    fireEvent.click(await screen.findByText("Create key"));
    await screen.findByText("Failed to retrieve the key lifetime limit");
    expect(screen.queryByText("Custom")).toBeNull();
  });

  it("should create a key with no expiry", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    fireEvent.click(await screen.findByText("Create key"));
    await type("Key name", uniqueName("key"));
    fireEvent.click(await screen.findByText("No expiry"));
    fireEvent.click(findButton("Create"));
    await screen.findByText(/^syk_/);
    const [created] = await client.auth.apiKeys.retrieve([id]);
    expect(created.expires.equals(TimeStamp.MAX)).toBe(true);
    fireEvent.click(findButton("Done"));
    await screen.findByText("Never");
  });

  it("should create a key that expires in 30 days", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    fireEvent.click(await screen.findByText("Create key"));
    await type("Key name", uniqueName("key"));
    fireEvent.click(await screen.findByText("30 days"));
    fireEvent.click(findButton("Create"));
    await screen.findByText(/^syk_/);
    fireEvent.click(findButton("Done"));
    await screen.findByText("in 30 days");
  });

  it("should create a key that expires at a custom time", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    fireEvent.click(await screen.findByText("Create key"));
    await type("Key name", uniqueName("key"));
    fireEvent.click(await screen.findByText("Custom"));
    await setExpiryDate("2020-01-01 00:00");
    await screen.findByText("Expiry must be in the future");
    fireEvent.click(findButton("Create"));
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(0);
    await setExpiryDate("2099-01-01 00:00");
    await waitFor(() =>
      expect(screen.queryByText("Expiry must be in the future")).toBeNull(),
    );
    fireEvent.click(findButton("Create"));
    await screen.findByText(/^syk_/);
    const [created] = await client.auth.apiKeys.retrieve([id]);
    expect(created.expires.equals(new TimeStamp(new Date(2099, 0, 1)))).toBe(true);
  });

  it("should show the hours or minutes left on a key that expires soon", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    const soon = async (left: TimeSpan): Promise<void> => {
      await client.auth.apiKeys.create({
        subject: id,
        name: uniqueName("key"),
        expiry: { type: "lifetime", value: left },
      });
    };
    await soon(TimeSpan.hours(5));
    await soon(TimeSpan.minutes(30));
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("in 5 hours");
    await screen.findByText("in 30 minutes");
  });

  it("should mark a key expired when it expires while the table is open", async () => {
    const clock = createTestClock();
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await client.auth.apiKeys.create({
      subject: id,
      name: uniqueName("key"),
      expiry: { type: "at", value: clock.now().add(TimeSpan.minutes(5)) },
    });
    await openModal(Credential.useModal, {
      client,
      params: { subject: id },
      clock: clock.now,
    });
    await screen.findByText("in 5 minutes");
    await clock.advance(TimeSpan.minutes(5));
    await screen.findByText("Expired");
  });

  it("should show an error when the custom time passes", async () => {
    const clock = createTestClock();
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, {
      client,
      params: { subject: id },
      clock: clock.now,
    });
    await screen.findByText("No API keys");
    fireEvent.click(await screen.findByText("Create key"));
    await type("Key name", uniqueName("key"));
    fireEvent.click(await screen.findByText("Custom"));
    await setExpiryDate(localTime(clock.now().add(TimeSpan.minutes(1)).date()));
    expect(screen.queryByText("Expiry must be in the future")).toBeNull();
    await clock.advance(TimeSpan.minutes(1));
    await screen.findByText("Expiry must be in the future");
  });

  it("should mark an expired key", async () => {
    const clock = createTestClock();
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await client.auth.apiKeys.create({
      subject: id,
      name: uniqueName("key"),
      expiry: { type: "at", value: clock.now().add(TimeSpan.minutes(1)) },
    });
    await clock.advance(TimeSpan.minutes(2));
    await openModal(Credential.useModal, {
      client,
      params: { subject: id },
      clock: clock.now,
    });
    await screen.findByText("Expired");
  });

  it("should stay open while a key saves", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    // A real key press takes longer than the save, so the save waits for it.
    const { promise: pressed, resolve: release } = Promise.withResolvers<void>();
    const save = client.auth.apiKeys.create.bind(client.auth.apiKeys);
    vi.spyOn(client.auth.apiKeys, "create").mockImplementation(async (props) => {
      await pressed;
      return await save(props);
    });
    const name = uniqueName("key");
    await createKey(name);
    expect(findButton("Cancel").getAttribute("aria-disabled")).toBe("true");
    await pressEscape();
    expect(screen.queryByLabelText(/^Key name/)).not.toBeNull();
    release();
    await screen.findByText(`Copy the key for ${name}`);
  });

  it("should keep a new key on screen until the user is done", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    const name = uniqueName("key");
    await createKey(name);
    await screen.findByText(`Copy the key for ${name}`);
    // the sign-in dialog under it keeps its own close button
    expect(screen.getAllByRole("button", { name: "Close", hidden: true })).toHaveLength(
      1,
    );
    await pressEscape();
    await pressEscape();
    expect(screen.getByText(/^syk_/)).toBeTruthy();
    fireEvent.click(findButton("Done"));
    await waitFor(() => expect(screen.queryByText(/^syk_/)).toBeNull());
  });

  it("should create one key when the submit keys are pressed in the name", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    const create = vi.spyOn(client.auth.apiKeys, "create");
    fireEvent.click(await screen.findByText("Create key"));
    const name = uniqueName("key");
    await type("Key name", name);
    await screen.findByText("Custom");
    screen.getByLabelText(/^Key name/).focus();
    pressSubmit();
    await screen.findByText(`Copy the key for ${name}`);
    expect(create).toHaveBeenCalledTimes(1);
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(1);
  });

  it("should create one key when Enter is pressed again while it saves", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    const { promise: pressed, resolve: release } = Promise.withResolvers<void>();
    const save = client.auth.apiKeys.create.bind(client.auth.apiKeys);
    const create = vi
      .spyOn(client.auth.apiKeys, "create")
      .mockImplementation(async (props) => {
        await pressed;
        return await save(props);
      });
    fireEvent.click(await screen.findByText("Create key"));
    const name = uniqueName("key");
    await type("Key name", name);
    await screen.findByText("Custom");
    const field = screen.getByLabelText(/^Key name/);
    fireEvent.keyDown(field, { key: "Enter" });
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    fireEvent.keyDown(field, { key: "Enter" });
    release();
    await screen.findByText(`Copy the key for ${name}`);
    expect(create).toHaveBeenCalledTimes(1);
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(1);
  });

  it("should create a key when Enter is pressed again after a failed create", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    const create = vi
      .spyOn(client.auth.apiKeys, "create")
      .mockRejectedValueOnce(new Error("no connection"));
    fireEvent.click(await screen.findByText("Create key"));
    const name = uniqueName("key");
    await type("Key name", name);
    await screen.findByText("Custom");
    const field = screen.getByLabelText(/^Key name/);
    fireEvent.keyDown(field, { key: "Enter" });
    await waitFor(() => {
      fireEvent.keyDown(field, { key: "Enter" });
      expect(create).toHaveBeenCalledTimes(2);
    });
    await screen.findByText(`Copy the key for ${name}`);
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(1);
  });

  it("should manage a rack's keys and offer no password", async () => {
    const client = createTestClient();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    expect(screen.queryByLabelText(/^New password/)).toBeNull();
    const name = uniqueName("key");
    await createKey(name);
    await screen.findByText(`Copy the key for ${name}`);
    expect(await client.auth.apiKeys.retrieve([id])).toHaveLength(1);
  });

  it("should draw the live session count with tabular digits", async () => {
    const client = createTestClient();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const name = uniqueName("key");
    await client.auth.apiKeys.create({ subject: id, name });
    await openModal(Credential.useModal, { client, params: { subject: id } });
    const row = await screen.findByLabelText(name);
    expect(treatment(await within(row).findByText("0"))).toBe("numeric");
  });

  it("should hide key actions the caller has no permission for", async () => {
    const owner = createTestClient();
    const r = await owner.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const name = uniqueName("key");
    await owner.auth.apiKeys.create({ subject: id, name });
    const viewer = await createTestClientWithRole(owner, "Viewer");
    await openModal(Credential.useModal, { client: viewer, params: { subject: id } });
    await screen.findByText(name);
    expect(screen.queryByText("Create key")).toBeNull();
    await openContextMenu(name);
    expect(screen.queryByText("Delete")).toBeNull();
  });

  it("should offer a rack key to a caller who may create and update racks", async () => {
    const owner = createTestClient();
    const r = await owner.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const changer = await createTestClientWithGrants(owner, {
      retrieve: [rack.TYPE_RESOURCE_ID],
      create: [rack.TYPE_RESOURCE_ID],
      update: [rack.TYPE_RESOURCE_ID],
    });
    await openModal(Credential.useModal, { client: changer, params: { subject: id } });
    expect(await screen.findByText("Create key")).toBeTruthy();
  });

  it("should offer no rack key to a caller who may only update racks", async () => {
    const owner = createTestClient();
    const r = await owner.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const changer = await createTestClientWithGrants(owner, {
      retrieve: [rack.TYPE_RESOURCE_ID],
      update: [rack.TYPE_RESOURCE_ID],
    });
    await openModal(Credential.useModal, { client: changer, params: { subject: id } });
    await screen.findByText("No API keys");
    await expectAlways(() => expect(screen.queryByText("Create key")).toBeNull());
  });

  it("should set the caller's own password given the current one", async () => {
    const self = await createTestClientWithRole(createTestClient(), "Viewer");
    const { username } = self.params;
    await self.auth.sessions.retrieve();
    const { subject } = self.auth;
    if (subject == null || username == null) throw new Error("not logged in");
    await openModal(Credential.useModal, { client: self, params: { subject } });
    await type("Current password", TEST_USER_PASSWORD);
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    await expectPassword(username, "changed-password");
  });

  it("should stay open while a password saves", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    // A real key press takes longer than the save, so the save waits for it.
    const { promise: pressed, resolve: release } = Promise.withResolvers<void>();
    const save = client.auth.passwords.set.bind(client.auth.passwords);
    vi.spyOn(client.auth.passwords, "set").mockImplementation(async (props) => {
      await pressed;
      return await save(props);
    });
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    await pressEscape();
    expect(screen.queryByLabelText(/^New password/)).not.toBeNull();
    release();
    expect(await screen.findByText("Successfully changed password")).toBeTruthy();
  });

  it("should let an owner set another user's password", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject, username } = await createTestUser(client, {
      role,
      username: uniqueName("user"),
    });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    expect(screen.queryByLabelText(/^Current password/)).toBeNull();
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    expect(await screen.findByText("Successfully changed password")).toBeTruthy();
    await type("New password", "again");
    expect(screen.queryByText("Successfully changed password")).toBeNull();
    await expectPassword(username, "changed-password");
  });

  it("should hold a new password outside the limits", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    const disabled = () => findButton("Set password").getAttribute("aria-disabled");
    // The new password and the password after a reset each state the limits.
    await waitFor(() =>
      expect(screen.getAllByText("Use 15 to 256 characters")).toHaveLength(2),
    );
    await type("New password", "a".repeat(14));
    expect(
      await screen.findAllByText("Password must be at least 15 characters long"),
    ).not.toHaveLength(0);
    expect(disabled()).toBe("true");
    await type("New password", "a".repeat(257));
    expect(
      await screen.findAllByText("Password must be at most 256 characters long"),
    ).not.toHaveLength(0);
    expect(disabled()).toBe("true");
    await type("New password", "a".repeat(15));
    await vi.waitFor(() => expect(disabled()).not.toBe("true"));
    expect(screen.queryByText(/^Password must be/)).toBeNull();
  });

  it("should notify when a login fails while an owner sets a password", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    let statuses: Status.NotificationSpec[] = [];
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
      extra: createElement(CaptureStatuses, {
        onStatuses: (next) => (statuses = next),
      }),
    });
    vi.spyOn(client.auth.passwords, "set").mockRejectedValue(
      new InvalidCredentialsError("invalid credentials"),
    );
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    await waitFor(() =>
      expect(statuses.map(({ message }) => message)).toEqual([
        "Failed to set password",
      ]),
    );
  });

  it("should create, then set a password when Enter is pressed in its field", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    const create = vi.spyOn(client.auth.passwords, "create");
    const set = vi.spyOn(client.auth.passwords, "set");
    const username = uniqueName("user");
    await type("Username", username);
    await type("Password", "short");
    await pressEnterIn(screen.getByLabelText(/^Password/));
    expect(create).not.toHaveBeenCalled();
    await type("Password", "created-password");
    await pressEnterIn(screen.getByLabelText(/^Password/));
    const field = await screen.findByLabelText(/^New password/);
    await expectPassword(username, "created-password");
    await type("New password", "short");
    await pressEnterIn(field);
    expect(set).not.toHaveBeenCalled();
    await type("New password", "changed-password");
    await pressEnterIn(field);
    await screen.findByText("Successfully changed password");
    await expectPassword(username, "changed-password");
  });

  describe("password managers", () => {
    // The username and password fields of the form that holds the labeled field.
    const formFields = async (label: string): Promise<string[][]> => {
      const field = await screen.findByLabelText<HTMLInputElement>(
        new RegExp(`^${label}`),
      );
      if (field.form == null) throw new Error(`${label} is in no form`);
      return [...field.form.querySelectorAll("input")].map((i) => [
        i.name,
        i.autocomplete,
      ]);
    };

    const accountOf = (): string => {
      const field = screen.getByLabelText<HTMLInputElement>(/^New password/);
      const account = field.form?.elements.namedItem("username");
      if (!(account instanceof HTMLInputElement)) throw new Error("no account");
      return account.value;
    };

    it("should save an own password under the caller's username", async () => {
      const self = await createTestClientWithRole(createTestClient(), "Viewer");
      await self.auth.sessions.retrieve();
      const { subject } = self.auth;
      if (subject == null) throw new Error("not logged in");
      await openModal(Credential.useModal, { client: self, params: { subject } });
      expect(await formFields("New password")).toEqual([
        ["username", "username"],
        ["current-password", "current-password"],
        ["new-password", "new-password"],
      ]);
      expect(accountOf()).toBe(self.params.username);
    });

    it("should save a reset under the other user's username", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const { user: subject, username } = await createTestUser(client, {
        role,
        username: uniqueName("user"),
      });
      await openModal(Credential.useModal, {
        client,
        params: { subject: user.resourceID(subject.key) },
      });
      expect(await formFields("New password")).toEqual([
        ["username", "username"],
        ["new-password", "new-password"],
      ]);
      expect(accountOf()).toBe(username);
      const renamed = uniqueName("renamed");
      await type("Username", renamed);
      fireEvent.click(findButton("Set username"));
      await waitFor(() => expect(accountOf()).toBe(renamed));
    });

    it("should not fill the first password of another user", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const subject = await client.users.create({ name: uniqueName("user"), role });
      await openModal(Credential.useModal, {
        client,
        params: { subject: user.resourceID(subject.key) },
      });
      await screen.findByText("Create password");
      expect(await formFields("Password")).toEqual([
        ["username", "username"],
        ["password", "new-password"],
      ]);
    });
  });

  it("should keep a typed password when the username changes", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, {
      role,
      username: uniqueName("user"),
    });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    await type("New password", "changed-password");
    await type("Username", uniqueName("renamed"));
    fireEvent.click(findButton("Set username"));
    await screen.findByText("Successfully changed username");
    expect(screen.getByLabelText(/^New password/)).toHaveProperty(
      "value",
      "changed-password",
    );
  });

  it("should change another user's username", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject, password } = await createTestUser(client, {
      role,
      username: uniqueName("user"),
    });
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(subject.key) },
    });
    const username = uniqueName("renamed");
    await type("Username", username);
    fireEvent.click(findButton("Set username"));
    await expectPassword(username, password);
  });

  it.each([
    ["rename", "Set username"],
    ["create", "Create password"],
  ])("should show a taken username at its field on a %s", async (change, action) => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { username: taken } = await createTestUser(client, {
      role,
      username: uniqueName("user"),
    });
    const { key } =
      change === "create"
        ? await client.users.create({ name: uniqueName("user"), role })
        : (await createTestUser(client, { role, username: uniqueName("user") })).user;
    await openModal(Credential.useModal, {
      client,
      params: { subject: user.resourceID(key) },
    });
    await screen.findByText(action);
    await type("Username", taken);
    if (change === "create") await type("Password", "created-password");
    fireEvent.click(findButton(action));
    expect(await screen.findByText("Username is already taken")).toBeTruthy();
    await type("Username", uniqueName("free"));
    expect(screen.queryByText("Username is already taken")).toBeNull();
  });

  it("should create a password for a user who has none", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    const username = uniqueName("user");
    await type("Username", username);
    await screen.findByText("Use 15 to 256 characters");
    await type("Password", "short");
    expect(
      await screen.findAllByText("Password must be at least 15 characters long"),
    ).not.toHaveLength(0);
    expect(findButton("Create password").getAttribute("aria-disabled")).toBe("true");
    await type("Password", "created-password");
    fireEvent.click(findButton("Create password"));
    await screen.findByLabelText(/^New password/);
    expect(screen.queryByText("Create password")).toBeNull();
    expect(await screen.findByText("Successfully created password")).toBeTruthy();
    const [created] = await client.auth.passwords.retrieve({ subjects: [id] });
    expect(created.username).toEqual(username);
    await expectPassword(username, "created-password");
  });

  it("should hide the password when the Core rejects passwords", async () => {
    answerMethods(["api_key"]);
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    await waitFor(() => expect(screen.queryByText("Password")).toBeNull());
  });

  it("should hide provider accounts when the Core rejects OIDC", async () => {
    answerMethods(["password", "api_key"]);
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    // the password form shows once the methods answer arrives
    await screen.findByLabelText(/^Password/);
    expect(screen.queryByText("Provider accounts")).toBeNull();
  });

  it("should offer invites on a Core that accepts only passwords", async () => {
    answerMethods(["password", "api_key"]);
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    expect(await screen.findByText("Create invite")).toBeTruthy();
    expect(screen.queryByText("Provider accounts")).toBeNull();
  });

  it("should offer no invite on a Core that accepts only passwords to a user with one", async () => {
    answerMethods(["password", "api_key"]);
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    // the password's form shows once the read that also gates the invite answers, and
    // the permission reads that would show the invite answer after it
    await screen.findByLabelText(/^New password/);
    await expectAlways(() => expect(screen.queryByText("Create invite")).toBeNull());
  });

  describe("live invites", () => {
    const REPLACE = "Are you sure you want to replace this invite?";
    const REVOKE = "Are you sure you want to revoke this invite?";

    const openWithInvite = async () => {
      answerMethods(["password", "api_key"]);
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const subject = await client.users.create({ name: uniqueName("user"), role });
      const id = user.resourceID(subject.key);
      const { invite } = await client.auth.oidc.invites.create(subject.key);
      const stored = async () => await client.auth.oidc.invites.retrieve([id]);
      await openModal(Credential.useModal, { client, params: { subject: id } });
      await screen.findByText(/^Invite expires/);
      return { client, invite, stored };
    };

    const answer = async (message: string, button: string): Promise<void> => {
      const dialog = await screen.findByRole("dialog", { name: message });
      fireEvent.click(within(dialog).getByRole("button", { name: button }));
      await waitFor(() => expect(screen.queryByText(message)).toBeNull());
    };

    it("should revoke the invite and hide its code once the user confirms", async () => {
      const { stored } = await openWithInvite();
      fireEvent.click(await screen.findByText("Replace invite"));
      await answer(REPLACE, "Replace");
      await screen.findByText(/^syi_/);
      fireEvent.click(await screen.findByText("Revoke"));
      await screen.findByText(/Its link and its code stop working/);
      await answer(REVOKE, "Revoke");
      await screen.findByText("Successfully revoked invite");
      expect(screen.queryByText(/^syi_/)).toBeNull();
      expect(await stored()).toEqual([]);
    });

    it("should replace the invite once the user confirms", async () => {
      const { invite, stored } = await openWithInvite();
      expect(screen.queryByText("Create invite")).toBeNull();
      fireEvent.click(await screen.findByText("Replace invite"));
      await screen.findByText(/code of the current invite stop working/);
      expect(await stored()).toEqual([invite]);
      await answer(REPLACE, "Replace");
      await screen.findByText(/^syi_/);
      const [replaced, ...rest] = await stored();
      expect(rest).toEqual([]);
      expect(replaced.expiry.after(invite.expiry)).toBe(true);
    });

    it.each([
      ["Replace invite", REPLACE],
      ["Revoke", REVOKE],
    ])("should keep the invite when the user cancels %s", async (button, message) => {
      const { invite, stored } = await openWithInvite();
      fireEvent.click(await screen.findByText(button));
      await answer(message, "Cancel");
      expect(await stored()).toEqual([invite]);
    });

    it.each([
      ["Revoke", REVOKE, "Revoke", "Replace invite", "delete"],
      ["Replace invite", REPLACE, "Replace", "Revoke", "create"],
    ] as const)(
      "should keep %s from running with another change",
      async (first, message, confirm, second, method) => {
        const { invites } = (await openWithInvite()).client.auth.oidc;
        const released = Promise.withResolvers<void>();
        const real = invites[method].bind(invites) as (key: string) => Promise<never>;
        vi.spyOn(invites, method).mockImplementation(async (key: string) => {
          await released.promise;
          return await real(key);
        });
        fireEvent.click(await screen.findByText(first));
        await answer(message, confirm);
        await waitFor(() =>
          expect(findButton(second).getAttribute("aria-disabled")).toBe("true"),
        );
        released.resolve();
        await screen.findByText(/^Successfully (created|revoked) invite$/);
      },
    );
  });

  it("should say how many live sessions end with a deleted key", async () => {
    const client = createTestClient();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const [used, idle] = [uniqueName("used"), uniqueName("idle")];
    const { token } = await client.auth.apiKeys.create({ subject: id, name: used });
    await client.auth.apiKeys.create({ subject: id, name: idle });
    const program = createTestClient({
      username: undefined,
      password: undefined,
      apiKey: token,
    });
    await program.auth.sessions.retrieve();
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await within(await screen.findByLabelText(used)).findByText("1");
    await openContextMenu(used);
    await clickAndSettle("Delete");
    await screen.findByText(/^This ends 1 live session\. A program that uses the key/);
    fireEvent.click(findButton("Cancel"));
    await waitFor(() => expect(screen.queryByText(/^This ends/)).toBeNull());
    await openContextMenu(idle);
    await clickAndSettle("Delete");
    await screen.findByText(/^A program that uses the key can no longer log in/);
  });

  it("should not guess the session count when the sessions fail to load", async () => {
    const client = createTestClient();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    const name = uniqueName("key");
    await client.auth.apiKeys.create({ subject: id, name });
    vi.spyOn(client.auth.sessions, "retrieve").mockRejectedValue(new Error("offline"));
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await within(await screen.findByLabelText(name)).findByText("Unknown");
    await openContextMenu(name);
    await clickAndSettle("Delete");
    await screen.findByText(/^This ends every session of the key\./);
  });

  it("should stay open while an invite is being created", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const subject = await client.users.create({ name: uniqueName("user"), role });
    const { held, release } = holdInviteCreate(subject.key);
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    fireEvent.click(await screen.findByText("Create invite"));
    await held;
    fireEvent.click(findDismissButton());
    expect(screen.queryByText("Create invite")).not.toBeNull();
    release();
    await screen.findByText(/^syi_/);
  });

  it("should keep a new invite code on screen until the user is done", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, { role });
    const { release } = holdInviteCreate(subject.key);
    release();
    const id = user.resourceID(subject.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    fireEvent.click(await screen.findByText("Create invite"));
    await screen.findByText(/^syi_/);
    // a password that saves meanwhile leaves the dialog open too
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    await screen.findByText("Successfully changed password");
    await pressEscape();
    expect(screen.getByText(/^syi_/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Close" })).toBeNull();
    fireEvent.click(findButton("Done"));
    await waitFor(() => expect(screen.queryByText(/^syi_/)).toBeNull());
  });

  it("should hide provider accounts for a rack", async () => {
    answerMethods(["password", "api_key", "oidc"]);
    const client = createTestClient();
    const r = await client.racks.create({ name: uniqueName("rack") });
    const id = rack.resourceID(r.key);
    await openModal(Credential.useModal, { client, params: { subject: id } });
    await screen.findByText("No API keys");
    await expectAlways(() =>
      expect(screen.queryByText("Provider accounts")).toBeNull(),
    );
  });

  it("should hide the username from a viewer who may not update the user", async () => {
    const self = await createTestClientWithRole(createTestClient(), "Viewer");
    await self.auth.sessions.retrieve();
    const { subject } = self.auth;
    if (subject == null) throw new Error("not logged in");
    await openModal(Credential.useModal, { client: self, params: { subject } });
    await screen.findByLabelText(/^New password/);
    expect(screen.queryByLabelText(/^Username/)).toBeNull();
  });

  it("should show the username to a viewer who may update the user", async () => {
    const client = createTestClient();
    const { key: role } = await createEmptyRole(client);
    const { user: subject } = await createTestUser(client, {
      role,
      username: uniqueName("user"),
    });
    const id = user.resourceID(subject.key);
    const viewer = await createTestClientWithGrants(client, {
      retrieve: [id],
      update: [id],
    });
    await openModal(Credential.useModal, { client: viewer, params: { subject: id } });
    expect(await screen.findByLabelText(/^Username/)).toBeTruthy();
  });

  it("should update the stored Core username when users rename their own", async () => {
    const self = await createTestClientWithGrants(createTestClient(), {
      update: [user.TYPE_RESOURCE_ID],
    });
    await self.auth.sessions.retrieve();
    const { subject } = self.auth;
    const { username } = self.params;
    if (subject == null || username == null) throw new Error("not logged in");
    const core = createCore("Local", { username, password: TEST_USER_PASSWORD });
    const { store } = await renderModalOpener(Credential.useModal, [{ subject }], {
      client: self,
      preloadedState: createCoreState([core], core.key),
    });
    const renamed = uniqueName("renamed");
    await type("Username", renamed);
    fireEvent.click(findButton("Set username"));
    await screen.findByText("Successfully changed username");
    await waitFor(() =>
      expect(store.getState()[Session.Core.SLICE_NAME].cores[core.key]).toMatchObject({
        username: renamed,
        password: TEST_USER_PASSWORD,
      }),
    );
  });

  it("should update the stored Core password when users change their own", async () => {
    const self = await createTestClientWithRole(createTestClient(), "Viewer");
    const { username } = self.params;
    await self.auth.sessions.retrieve();
    const { subject } = self.auth;
    if (subject == null || username == null) throw new Error("not logged in");
    const core = createCore("Local", { username, password: TEST_USER_PASSWORD });
    const { store } = await renderModalOpener(Credential.useModal, [{ subject }], {
      client: self,
      preloadedState: createCoreState([core], core.key),
    });
    await type("Current password", TEST_USER_PASSWORD);
    await type("New password", "changed-password");
    fireEvent.click(findButton("Set password"));
    await screen.findByText("Successfully changed password");
    const stored = store.getState()[Session.Core.SLICE_NAME].cores[core.key];
    expect(stored.password).toEqual("changed-password");
  });

  describe("sessions", () => {
    // Opens the dialog on another user with two open sessions.
    const openWithSessions = async (caller?: (id: resource.ID) => Promise<Synnax>) => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const {
        user: subject,
        username,
        password,
      } = await createTestUser(client, { role });
      for (const clientName of ["Bench script", "Night shift"])
        await createTestClient({
          username,
          password,
          clientName,
        }).auth.sessions.retrieve();
      const id = user.resourceID(subject.key);
      await openModal(Credential.useModal, {
        client: (await caller?.(id)) ?? client,
        params: { subject: id },
      });
      await screen.findByText("Bench script");
      await screen.findByText("Night shift");
      return { client, id };
    };

    it("should log out all sessions of another user", async () => {
      const { client, id } = await openWithSessions();
      fireEvent.click(await screen.findByText("Log out all sessions"));
      await screen.findByText("Log out all sessions?");
      fireEvent.click(findButton("Log out"));
      await screen.findByText("Logged out 2 sessions");
      await screen.findByText("No open sessions");
      expect(await client.auth.sessions.retrieve([id])).toHaveLength(0);
    });

    it("should log out one session", async () => {
      const { client, id } = await openWithSessions();
      await screen.findByText("Log out all sessions");
      // the newest session is first
      fireEvent.click(getIconButton(document.body, "logout"));
      await screen.findByText("Log out Night shift?");
      fireEvent.click(findButton("Log out"));
      await screen.findByText("Logged out session");
      await waitFor(() => expect(screen.queryByText("Night shift")).toBeNull());
      const left = await client.auth.sessions.retrieve([id]);
      expect(left.map((s) => s.origin?.client)).toEqual(["Bench script"]);
    });

    it("should show when each session was last used", async () => {
      const client = createTestClient();
      const retrieve = vi.spyOn(client.auth.sessions, "retrieve");
      await openWithSessions(async () => client);
      // An open stream moves the last use, so compare with the answer the dialog got.
      const listed: auth.Session[] = await retrieve.mock.results[0].value;
      expect(listed).toHaveLength(2);
      for (const { origin, lastActive } of listed) {
        if (origin == null) throw new Error("the session has no origin");
        const opened = origin.created.toString("dateTime", "local");
        const used = lastActive.toString("dateTime", "local");
        const text = `${origin.address}, opened ${opened}, last used ${used}`;
        expect(screen.getAllByText(text)).not.toHaveLength(0);
      }
      expect(screen.getAllByText(/, last used /)).toHaveLength(2);
    });

    it("should show only the last use of a session with no origin", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const {
        user: subject,
        username,
        password,
      } = await createTestUser(client, {
        role,
      });
      await createTestClient({ username, password }).auth.sessions.retrieve();
      const id = user.resourceID(subject.key);
      const [session] = await client.auth.sessions.retrieve([id]);
      // Only an earlier release opens a session with no origin.
      vi.spyOn(client.auth.sessions, "retrieve").mockResolvedValue([
        { ...session, origin: undefined },
      ]);
      await openModal(Credential.useModal, { client, params: { subject: id } });
      const used = session.lastActive.toString("dateTime", "local");
      await screen.findByText(`Last used ${used}`);
      expect(screen.queryByText(/opened/)).toBeNull();
    });

    it("should offer no log out to a caller who may not delete the user", async () => {
      await openWithSessions(
        async (id) =>
          await createTestClientWithGrants(createTestClient(), {
            retrieve: [id],
            update: [id],
          }),
      );
      // the username shows once the caller's permissions load
      await screen.findByLabelText(/^Username/);
      await expectAlways(() =>
        expect(queryIconButton(document.body, "logout")).toBeNull(),
      );
    });

    it("should drop the sessions that a new password ends", async () => {
      await openWithSessions();
      await type("New password", "changed-password");
      fireEvent.click(findButton("Set password"));
      await screen.findByText("Successfully changed password");
      await screen.findByText("No open sessions");
    });
  });

  describe("provider accounts", () => {
    // No IdP backs the test Core, so the client reads and unlinks a stand-in link.
    const PROVIDER: auth.OIDCLogin = {
      provider: "company-sso",
      issuer: "https://sso.example.com",
      authorizationEndpoint: "https://sso.example.com/authorize",
      clientId: "synnax",
    };

    interface OpenWithLinkParams {
      /** Whether the session logged in with the account. */
      current?: boolean;
      methods?: string[];
      /** The user with the account. Defaults to the caller. */
      other?: resource.ID;
      /** The issuer of the account. Defaults to that of the offered provider. */
      issuer?: string;
      /** The issuer of a second account of the user. */
      second?: string;
    }

    const openWithLink = async ({
      current = false,
      methods = ["password", "api_key", "oidc"],
      other,
      issuer = PROVIDER.issuer,
      second,
    }: OpenWithLinkParams = {}) => {
      answerMethods(methods, [PROVIDER]);
      const client = createTestClient();
      await client.auth.sessions.retrieve();
      const { session } = client.auth;
      const subject = other ?? client.auth.subject;
      if (subject == null || session == null) throw new Error("not logged in");
      const link: auth.oidc.Link = {
        key: current ? session.credential : uuid.create(),
        user: subject.key,
        issuer,
        account: "1234567890",
        label: "ada@example.com",
      };
      const links = [link];
      if (second != null)
        links.push({ ...link, key: uuid.create(), issuer: second, label: "second" });
      vi.spyOn(client.auth.oidc, "retrieve").mockResolvedValue(links);
      const unlink = vi.spyOn(client.auth.oidc, "unlink").mockResolvedValue();
      const retrieveSessions = vi.spyOn(client.auth.sessions, "retrieve");
      await openModal(Credential.useModal, { client, params: { subject } });
      await screen.findByText("ada@example.com");
      // the providers name an account, or offer to link one, once they load
      await screen.findAllByText(
        issuer === PROVIDER.issuer ? PROVIDER.provider : `Link ${PROVIDER.provider}`,
      );
      fireEvent.click(getIconButtons(document.body, "delete")[0]);
      await screen.findByText("Are you sure you want to unlink ada@example.com?");
      return { link, unlink, retrieveSessions };
    };

    it("should unlink an account once the user confirms", async () => {
      const { link, unlink, retrieveSessions } = await openWithLink();
      const reads = retrieveSessions.mock.calls.length;
      expect(screen.getByText(/can no longer log in with this/)).toBeTruthy();
      fireEvent.click(findButton("Unlink"));
      await screen.findByText("Successfully unlinked account");
      expect(unlink).toHaveBeenCalledWith(link.key);
      await waitFor(() => expect(retrieveSessions).toHaveBeenCalledTimes(reads + 1));
    });

    it("should keep the account when the user cancels", async () => {
      const { unlink } = await openWithLink();
      fireEvent.click(findButton("Cancel"));
      await waitFor(() =>
        expect(screen.queryByText(/Are you sure you want to unlink/)).toBeNull(),
      );
      await expectAlways(() => expect(unlink).not.toHaveBeenCalled());
      expect(screen.getByText("ada@example.com")).toBeTruthy();
    });

    it("should say that unlinking the session's own account ends it", async () => {
      await openWithLink({ current: true });
      expect(screen.getByText(/so unlinking it ends this session/)).toBeTruthy();
    });

    it("should warn before a user with no password loses the last login", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { key } = await owner.users.create({ name: uniqueName("user"), role });
      await openWithLink({ other: user.resourceID(key) });
      expect(
        await screen.findByText(/^This is the user's only way to log/),
      ).toBeTruthy();
    });

    const WARNING = /^This is your only way to log in/;
    const OIDC_ONLY = ["api_key", "oidc"];
    const DROPPED = "https://dropped.example.com";

    it("should not count an account of a provider the Core dropped", async () => {
      await openWithLink({ methods: OIDC_ONLY, second: DROPPED });
      expect(await screen.findByText(WARNING)).toBeTruthy();
    });

    it("should not warn when the user has another account that logs in", async () => {
      await openWithLink({ methods: OIDC_ONLY, second: PROVIDER.issuer });
      expect(screen.getByText(/can no longer log in with this/)).toBeTruthy();
      expect(screen.queryByText(WARNING)).toBeNull();
    });

    it("should not warn about an account that could not log in", async () => {
      await openWithLink({ methods: OIDC_ONLY, issuer: DROPPED });
      expect(screen.getByText(/can no longer log in with this/)).toBeTruthy();
      expect(screen.queryByText(WARNING)).toBeNull();
    });

    it("should warn the caller when the Core accepts no passwords", async () => {
      await openWithLink({ methods: OIDC_ONLY, current: true });
      const warning = await screen.findByText(WARNING);
      expect(warning.textContent).toContain("also ends this session");
    });
  });
});
