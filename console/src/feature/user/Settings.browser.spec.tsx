// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type auth, type Synnax, user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientAs,
  createTestUser,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { createScriptClient } from "@/feature/embedded/testutil";
import { User } from "@/feature/user";
import { answerMethods } from "@/platform/core/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore, createCoreState } from "@/session/core/testutil";
import {
  awaitGranted,
  CaptureStatuses,
  clickAndSettle,
  type ConsolePreloadedState,
  createConsoleWrapper,
  getIconButton,
} from "@/testutil";

const client = createTestClient();

const PASSWORD = "synnax-password";

interface Login {
  u: user.User;
  username: string;
  as: Synnax;
}

const logInAs = async (roleName: string): Promise<Login> => {
  const roles = await client.access.roles.retrieve({});
  const role = roles.find((r) => r.name === roleName);
  if (role == null) throw new Error(`no role named ${roleName}`);
  const { user: u, username } = await createTestUser(client, {
    role: role.key,
    username: uniqueName("user"),
    password: PASSWORD,
  });
  return { u, username, as: createTestClientAs(username, PASSWORD) };
};

const renderAs = async (
  as: Synnax,
  ui: ReactElement,
  preloadedState?: ConsolePreloadedState,
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: as, preloadedState });
  await act(async () => {
    render(ui, { wrapper });
  });
};

const type = async (label: string, value: string): Promise<void> => {
  fireEvent.change(await screen.findByLabelText(new RegExp(`^${label}`)), {
    target: { value },
  });
};

describe("User.ProfileSettings", () => {
  it("should rename the logged-in user when the name field loses focus", async () => {
    const { u, as } = await logInAs("Owner");
    await awaitGranted(as, user.resourceID(u.key), "update");
    await renderAs(as, <User.ProfileSettings />);
    const input = await screen.findByRole("textbox", { name: "Name" });
    const name = uniqueName("renamed");
    fireEvent.change(input, { target: { value: name } });
    fireEvent.blur(input);
    await expect.poll(async () => (await client.users.retrieve(u.key)).name).toBe(name);
  });

  it("should log out the other sessions of the user, and keep this one", async () => {
    const { username, as } = await logInAs("Engineer");
    await as.auth.sessions.retrieve();
    const others = ["Bench script", "Night shift"].map((clientName) =>
      createTestClient({ username, password: PASSWORD, clientName }),
    );
    for (const other of others) await other.auth.sessions.retrieve();
    await renderAs(
      as,
      <>
        <User.ProfileSettings />
        <Modals.Stack />
      </>,
    );
    expect(await screen.findByText("Bench script")).toBeTruthy();
    expect(await screen.findByText("Night shift")).toBeTruthy();
    expect(screen.getAllByText("This session")).toHaveLength(1);
    expect(screen.getAllByText(/^\S+, opened \S+/)).toHaveLength(3);
    // the own session shows no last use
    expect(screen.getAllByText(/, last used /)).toHaveLength(2);
    await clickAndSettle("Log out other sessions");
    expect((await as.auth.sessions.retrieve()).length).toBe(3);
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Log out" }));
    expect(await screen.findByText("Logged out 2 sessions")).toBeTruthy();
    await waitFor(() => expect(screen.queryByText("Bench script")).toBeNull());
    const left = await as.auth.sessions.retrieve();
    expect(left.map((s) => s.key)).toEqual([as.auth.session?.key]);
    expect(screen.queryByText("Log out other sessions")).toBeNull();
  });

  it("should remove the spaces at the ends of a new name", async () => {
    const { u, as } = await logInAs("Owner");
    await awaitGranted(as, user.resourceID(u.key), "update");
    await renderAs(as, <User.ProfileSettings />);
    const input = await screen.findByRole("textbox", { name: "Name" });
    const name = uniqueName("spaced");
    fireEvent.change(input, { target: { value: ` ${name} ` } });
    fireEvent.blur(input);
    await expect.poll(async () => (await client.users.retrieve(u.key)).name).toBe(name);
  });

  it("should show the name as text to a user who cannot rename users", async () => {
    const { u, as } = await logInAs("Engineer");
    await renderAs(as, <User.ProfileSettings />);
    expect(await screen.findByText(u.name)).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "Name" })).toBeNull();
  });

  it("should show the username of the selected Core connection", async () => {
    const { as } = await logInAs("Engineer");
    const core = createCore("Local", { username: uniqueName("login") });
    await renderAs(as, <User.ProfileSettings />, createCoreState([core], core.key));
    expect(await screen.findByText(core.username)).toBeTruthy();
  });

  it("should hide the username of a Core logged in through a provider", async () => {
    const { as } = await logInAs("Engineer");
    const core = createCore("Local", { username: "" });
    await renderAs(as, <User.ProfileSettings />, createCoreState([core], core.key));
    await screen.findByText("Name");
    expect(screen.queryByText("Username")).toBeNull();
  });

  it("should log out of the selected Core", async () => {
    const { as } = await logInAs("Engineer");
    const core = createCore("Local");
    const { wrapper, store } = await createConsoleWrapper({
      client: as,
      preloadedState: createCoreState([core], core.key),
    });
    await act(async () => {
      render(<User.ProfileSettings />, { wrapper });
    });
    fireEvent.click(await screen.findByRole("button", { name: "Log out" }));
    await waitFor(() =>
      expect(Session.Core.selectSelected(store.getState())).toBeUndefined(),
    );
  });

  it("should change the logged-in user's password", async () => {
    const { username, as } = await logInAs("Engineer");
    await renderAs(as, <User.ProfileSettings />);
    const next = "changed-password";
    await type("Current password", PASSWORD);
    await type("New password", next);
    await act(async () => {
      fireEvent.click(findButton("Set password"));
    });
    expect(await screen.findByText("Successfully changed password")).toBeTruthy();
    await expect(
      createTestClientAs(username, next).auth.sessions.retrieve(),
    ).resolves.toBeDefined();
  });

  describe("a current password that the Core refuses", () => {
    const renderCapturing = async (as: Synnax): Promise<() => string[]> => {
      let statuses: Status.NotificationSpec[] = [];
      await renderAs(
        as,
        <>
          <User.ProfileSettings />
          <CaptureStatuses onStatuses={(next) => (statuses = next)} />
        </>,
      );
      return () => statuses.map(({ message }) => message);
    };

    it("should show the error at the field and no notification", async () => {
      const { as } = await logInAs("Engineer");
      const messages = await renderCapturing(as);
      await type("Current password", "not-the-password");
      await type("New password", "changed-password");
      const button = findButton("Set password");
      const { top } = button.getBoundingClientRect();
      fireEvent.click(button);
      expect(await screen.findByText("Current password is wrong")).toBeTruthy();
      expect(button.getBoundingClientRect().top).toBe(top);
      const field = screen.getByLabelText(/^Current password/);
      expect(field.getAttribute("aria-invalid")).toBe("true");
      expect(messages()).toEqual([]);
      await type("Current password", PASSWORD);
      expect(screen.queryByText("Current password is wrong")).toBeNull();
      fireEvent.click(findButton("Set password"));
      expect(await screen.findByText("Successfully changed password")).toBeTruthy();
    });

    it("should check the length of the new password only", async () => {
      const { as } = await logInAs("Engineer");
      await renderAs(as, <User.ProfileSettings />);
      const wrong = "Current password is wrong";
      const short = "Password must be at least 15 characters long";
      await type("Current password", "short");
      await type("New password", "changed-password");
      expect(screen.queryAllByText(short)).toEqual([]);
      fireEvent.click(findButton("Set password"));
      expect(await screen.findByText(wrong)).toBeTruthy();
      await type("New password", "short");
      expect(screen.queryAllByText(short)).not.toEqual([]);
      expect(screen.queryByText(wrong)).not.toBeNull();
      await type("New password", "changed-password");
      expect(screen.queryAllByText(short)).toEqual([]);
      expect(screen.queryByText(wrong)).not.toBeNull();
      await type("New password", "short");
      await type("Current password", PASSWORD);
      expect(screen.queryByText(wrong)).toBeNull();
      expect(screen.queryAllByText(short)).not.toEqual([]);
    });

    it("should notify when the session ended and its login fails", async () => {
      const { u, as } = await logInAs("Engineer");
      const messages = await renderCapturing(as);
      await type("Current password", "changed-password");
      await type("New password", "another-password");
      await client.auth.passwords.set({
        subject: user.resourceID(u.key),
        password: "changed-password",
      });
      fireEvent.click(findButton("Set password"));
      await waitFor(() => expect(messages()).toContain("Failed to set password"));
      expect(screen.queryByText("Current password is wrong")).toBeNull();
    });

    it("should ask for a missing current password at the field", async () => {
      const { as } = await logInAs("Engineer");
      const messages = await renderCapturing(as);
      await type("New password", "changed-password");
      fireEvent.click(findButton("Set password"));
      expect(await screen.findByText("Current password is required")).toBeTruthy();
      expect(messages()).toEqual([]);
    });
  });

  it("should hide the password card when the Core refuses passwords", async () => {
    answerMethods(["api_key"]);
    const { as } = await logInAs("Engineer");
    await renderAs(as, <User.ProfileSettings />);
    await screen.findByText("Name");
    await waitFor(() => expect(screen.queryByText("Password")).toBeNull());
  });

  it("should offer a user with no password to create one", async () => {
    // the page streams live updates, which needs the reads of a built-in role
    const roles = await client.access.roles.retrieve({});
    const role = roles.find((r) => r.name === "Engineer");
    if (role == null) throw new Error("no role named Engineer");
    const created = await client.users.create({
      name: uniqueName("user"),
      role: role.key,
    });
    const { token } = await client.auth.apiKeys.create({
      subject: user.resourceID(created.key),
      name: uniqueName("key"),
    });
    const as = createScriptClient(token);
    await renderAs(as, <User.ProfileSettings />);
    expect(await screen.findByText("Create password")).toBeTruthy();
    expect(screen.queryByLabelText(/^Current password/)).toBeNull();
  });
});

describe("User.ProfileSettings sign-in", () => {
  const LINKED: auth.OIDCLogin = {
    provider: "company-sso",
    issuer: "https://sso.example.com",
    authorizationEndpoint: "https://sso.example.com/authorize",
    clientId: "synnax",
  };
  const UNLINKED: auth.OIDCLogin = {
    ...LINKED,
    provider: "other-sso",
    issuer: "https://other.example.com",
  };

  // No provider backs the test Core, so the client reads and unlinks a stand-in link.
  const renderEngineer = async () => {
    answerMethods(["password", "api_key", "oidc"], [LINKED, UNLINKED]);
    const { u, as } = await logInAs("Engineer");
    const link: auth.oidc.Link = {
      key: uuid.create(),
      user: u.key,
      issuer: LINKED.issuer,
      account: "1234567890",
      label: "ada@example.com",
    };
    vi.spyOn(as.auth.oidc, "retrieve").mockResolvedValue([link]);
    const unlink = vi.spyOn(as.auth.oidc, "unlink").mockResolvedValue();
    await renderAs(
      as,
      <>
        <User.ProfileSettings />
        <Modals.Stack />
      </>,
    );
    await screen.findByText("ada@example.com");
    return { link, unlink };
  };

  it("should show an Engineer their password form and provider accounts", async () => {
    await renderEngineer();
    expect(screen.getByText("Sign-in")).toBeTruthy();
    expect(await screen.findByLabelText(/^Current password/)).toBeTruthy();
    // the providers load after the links
    expect(await screen.findByText(`Link ${UNLINKED.provider}`)).toBeTruthy();
    expect(screen.getByText(LINKED.provider)).toBeTruthy();
    expect(screen.queryByText(`Link ${LINKED.provider}`)).toBeNull();
  });

  it("should let an Engineer unlink their own account", async () => {
    const { link, unlink } = await renderEngineer();
    fireEvent.click(getIconButton(document.body, "delete"));
    await screen.findByText("Are you sure you want to unlink ada@example.com?");
    fireEvent.click(findButton("Unlink"));
    await screen.findByText("Successfully unlinked account");
    expect(unlink).toHaveBeenCalledWith(link.key);
  });

  it("should hide provider accounts when the Core refuses OIDC", async () => {
    answerMethods(["password", "api_key"]);
    const { as } = await logInAs("Engineer");
    await renderAs(as, <User.ProfileSettings />);
    await screen.findByLabelText(/^Current password/);
    expect(screen.queryByText("Provider accounts")).toBeNull();
  });
});

describe("User.KeySettings", () => {
  it("should create an API key for the logged-in user", async () => {
    const { u, as } = await logInAs("Engineer");
    await renderAs(
      as,
      <>
        <User.KeySettings />
        <Modals.Stack />
      </>,
    );
    await screen.findByText("No API keys");
    fireEvent.click(findButton("Create key"));
    const name = uniqueName("key");
    await type("Key name", name);
    // Create waits for the expiry choices.
    await screen.findByText("Custom");
    fireEvent.click(findButton("Create"));
    await screen.findByText(`Copy the key for ${name}`);
    // Copying the token is the main action, so its button carries a label.
    const copy = screen.getByRole("button", { name: "Copy API key" });
    expect(copy.textContent?.trim()).toBe("Copy");
    fireEvent.click(findButton("Done"));
    await screen.findByText(name);
    const keys = await client.auth.apiKeys.retrieve([user.resourceID(u.key)]);
    expect(keys.map((k) => k.name)).toEqual([name]);
  });

  it("should delete an API key from its menu after confirming", async () => {
    const { u, as } = await logInAs("Engineer");
    const { key } = await as.auth.apiKeys.create({ name: uniqueName("key") });
    await renderAs(
      as,
      <>
        <User.KeySettings />
        <Modals.Stack />
      </>,
    );
    const more = await screen.findByRole("button", {
      name: `More actions for ${key.name}`,
    });
    await act(async () => {
      fireEvent.click(more);
    });
    await clickAndSettle("Delete");
    const confirm = await screen.findByRole("button", { name: "Delete" });
    await act(async () => {
      fireEvent.click(confirm);
    });
    await waitFor(() => expect(screen.queryByText(key.name)).toBeNull());
    expect(await client.auth.apiKeys.retrieve([user.resourceID(u.key)])).toEqual([]);
  });
});
