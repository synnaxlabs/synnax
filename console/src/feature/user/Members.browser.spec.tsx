// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, NotFoundError, type Synnax, user } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientAs,
  createTestClientWithPolicy,
  createTestUser,
  TEST_PICTURE,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { User } from "@/feature/user";
import { answerMethods } from "@/platform/core/testutil";
import { Modals } from "@/platform/modals";
import { findButton } from "@/platform/modals/testutil";
import {
  awaitGranted,
  awaitOptionCount,
  awaitTextEditingElement,
  clickAndSettle,
  commitTextEdit,
  createConsoleWrapper,
  openContextMenu,
  queryIcon,
} from "@/testutil";

const client = createTestClient();

const roleKey = async (name: string): Promise<access.role.Key> => {
  const roles = await client.access.roles.retrieve({});
  const role = roles.find((r) => r.name === name);
  if (role == null) throw new Error(`no role named ${name}`);
  return role.key;
};

const createUser = async (
  role: string,
  username = uniqueName("user"),
): Promise<user.User> => {
  const created = await createTestUser(client, {
    role: await roleKey(role),
    username,
    password: "synnax-password",
  });
  return created.user;
};

const renderMembers = async (as: Synnax = client): Promise<void> => {
  const { wrapper: Console } = await createConsoleWrapper({ client: as });
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      {children}
      <Modals.Stack />
    </Console>
  );
  await act(async () => {
    render(<User.Members />, { wrapper });
  });
};

// The Core holds users from other tests, so each test searches until only its own users
// are listed.
const search = async (term: string, count = 1): Promise<void> => {
  fireEvent.change(await screen.findByPlaceholderText("Search users"), {
    target: { value: term },
  });
  await awaitOptionCount(count);
};

// A username can equal the name of its user, so the text alone does not find the line.
const openMenu = async (name: string): Promise<void> =>
  await openContextMenu(() => screen.getByRole("option", { name }));

const confirmDelete = async (): Promise<void> => {
  await clickAndSettle("Delete");
  const confirm = await screen.findByRole("button", { name: "Delete" });
  await act(async () => {
    fireEvent.click(confirm);
  });
};

const selectAll = (): void =>
  screen
    .getAllByRole("checkbox", { name: "Select" })
    .forEach((box) => fireEvent.click(box));

// An Owner who is not the root user, so only being logged in locks their own line.
const logInAsOwner = async (username = uniqueName("owner")) => {
  const owner = await createUser("Owner", username);
  const as = createTestClientAs(username, "synnax-password");
  await awaitGranted(as, user.resourceID(owner.key), "update");
  await awaitGranted(as, user.resourceID(owner.key), "delete");
  await awaitGranted(as, access.role.TYPE_RESOURCE_ID, "update");
  return { owner, as };
};

const deleted = async (key: user.Key): Promise<boolean> => {
  try {
    await client.users.retrieve(key);
    return false;
  } catch (e) {
    return NotFoundError.matches(e);
  }
};

describe("User.Members", () => {
  it("should list a user with their role", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    expect(await screen.findByText("Operator")).toBeTruthy();
  });

  describe("logins", () => {
    const createBare = async (): Promise<user.User> =>
      await client.users.create({
        name: uniqueName("user"),
        role: await roleKey("Viewer"),
      });

    const findMember = async (name: string) =>
      within(await screen.findByRole("option", { name }));

    it("should show the username and the login methods of a user", async () => {
      const username = uniqueName("ada");
      const u = await createUser("Viewer", username);
      const name = uniqueName("Ada");
      await client.users.rename(u.key, name);
      await client.auth.apiKeys.create({
        subject: user.resourceID(u.key),
        name: "script",
      });
      await renderMembers();
      await search(name);
      const member = await findMember(name);
      expect(await member.findByText("Password, API key")).toBeTruthy();
      expect(member.getByText(username)).toBeTruthy();
      expect(member.queryByText("Cannot log in")).toBeNull();
    });

    it("should mark a user who cannot log in until they get a password", async () => {
      const u = await createBare();
      await renderMembers();
      await search(u.name);
      const member = await findMember(u.name);
      expect(await member.findByText("Cannot log in")).toBeTruthy();
      expect(member.getByTitle("No username").textContent).toBe("-");
      await openMenu(u.name);
      await clickAndSettle("Manage sign-in");
      const username = uniqueName("ada");
      fireEvent.change(await screen.findByLabelText(/^Username/), {
        target: { value: username },
      });
      fireEvent.change(screen.getByLabelText(/^Password/), {
        target: { value: "synnax-password" },
      });
      fireEvent.click(findButton("Create password"));
      await screen.findByText("Successfully created password");
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      expect(await member.findByText("Password")).toBeTruthy();
      expect(member.getByText(username)).toBeTruthy();
      expect(member.queryByTitle("No username")).toBeNull();
      expect(member.queryByText("Cannot log in")).toBeNull();
    });

    it("should show a login that changed while the page was closed", async () => {
      const u = await createBare();
      const as = createTestClient();
      await renderMembers(as);
      await search(u.name);
      const before = await findMember(u.name);
      expect(await before.findByText("Cannot log in")).toBeTruthy();
      cleanup();
      await client.auth.apiKeys.create({
        subject: user.resourceID(u.key),
        name: "script",
      });
      await renderMembers(as);
      await search(u.name);
      const after = await findMember(u.name);
      expect(await after.findByText("API key")).toBeTruthy();
    });

    it("should show the login of a user who was just registered", async () => {
      const name = uniqueName("user");
      await renderMembers();
      fireEvent.click(await screen.findByText("Register user"));
      fireEvent.change(await screen.findByLabelText(/^Name/), {
        target: { value: name },
      });
      fireEvent.click(screen.getByText("Select role"));
      fireEvent.change(await screen.findByPlaceholderText("Search roles..."), {
        target: { value: "Viewer" },
      });
      fireEvent.click(await screen.findByRole("option", { name: /^Viewer/ }));
      fireEvent.click(findButton("Register"));
      await screen.findByText("No API keys");
      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      await search(name);
      const member = await findMember(name);
      expect(await member.findByText(/^(Cannot log in|Invited)$/)).toBeTruthy();
    });

    it("should show a user with an invite as invited", async () => {
      const u = await createBare();
      await client.auth.oidc.invites.create(u.key);
      await renderMembers();
      await search(u.name);
      const member = await findMember(u.name);
      expect(await member.findByText("Invited")).toBeTruthy();
      expect(member.queryByText("Cannot log in")).toBeNull();
    });

    it("should say why the logins are missing after a failed read", async () => {
      const u = await createBare();
      const as = createTestClient();
      vi.spyOn(as.auth.oidc.invites, "retrieve").mockRejectedValue(
        new Error("no connection"),
      );
      await renderMembers(as);
      expect(await screen.findByText("Failed to retrieve logins")).toBeTruthy();
      expect(screen.getByText("no connection")).toBeTruthy();
      await search(u.name);
      const member = await findMember(u.name);
      expect(member.queryByText("Cannot log in")).toBeNull();
    });

    it("should not count a password or a key that the Core refuses", async () => {
      const u = await createUser("Viewer");
      await client.auth.apiKeys.create({
        subject: user.resourceID(u.key),
        name: "script",
      });
      answerMethods(["oidc"]);
      await renderMembers();
      await search(u.name);
      const member = await findMember(u.name);
      expect(await member.findByText("Cannot log in")).toBeTruthy();
    });
  });

  it("should show the initials of a user beside their name", async () => {
    const u = await createUser("Operator");
    // A digit at the end of a name takes the place of the second initial.
    const name = `Zed ${uniqueName("quill")} crew`;
    await client.users.rename(u.key, name);
    await renderMembers();
    await search(name);
    const member = await screen.findByRole("option", { name });
    expect(within(member).getByText("ZQ")).toBeTruthy();
  });

  it("should show the picture of a user beside their name", async () => {
    const u = await createUser("Operator");
    await client.avatars.set(TEST_PICTURE, { user: u.key });
    await renderMembers();
    await search(u.name);
    const member = await screen.findByRole("option", { name: u.name });
    await waitFor(() => expect(member.querySelector("img")).not.toBeNull());
  });

  it("should let an Owner remove the picture of another user", async () => {
    const u = await createUser("Operator");
    await client.avatars.set(TEST_PICTURE, { user: u.key });
    const { as } = await logInAsOwner();
    await renderMembers(as);
    await search(u.name);
    const member = await screen.findByRole("option", { name: u.name });
    await waitFor(() => expect(member.querySelector("img")).not.toBeNull());
    await openMenu(u.name);
    await clickAndSettle("Remove picture");
    await waitFor(() => expect(member.querySelector("img")).toBeNull());
    const [stored] = await client.avatars.retrieve({ users: [u.key] });
    expect(stored.source).toBe("removed");
  });

  it("should not offer Remove picture for a user with none", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    await openMenu(u.name);
    expect(await screen.findByText("Manage sign-in")).toBeTruthy();
    expect(screen.queryByText("Remove picture")).toBeNull();
  });

  it("should not offer Remove picture to a user who may not update users", async () => {
    const u = await createUser("Operator");
    await client.avatars.set(TEST_PICTURE, { user: u.key });
    const limited = await createTestClientWithPolicy(client, {
      name: uniqueName("policy"),
      objects: [user.TYPE_RESOURCE_ID, access.role.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    await awaitGranted(limited, user.TYPE_RESOURCE_ID, "retrieve");
    await renderMembers(limited);
    await search(u.name);
    const member = await screen.findByRole("option", { name: u.name });
    await waitFor(() => expect(member.querySelector("img")).not.toBeNull());
    await openMenu(u.name);
    expect(await screen.findByText("Reload Console")).toBeTruthy();
    expect(screen.queryByText("Remove picture")).toBeNull();
  });

  it("should change a user's role in place", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    await clickAndSettle("Operator");
    // Other tests leave roles on the Core, so the first page of roles can miss Viewer.
    fireEvent.change(await screen.findByPlaceholderText("Search roles..."), {
      target: { value: "Viewer" },
    });
    await clickAndSettle("Viewer");
    const viewer = await roleKey("Viewer");
    await expect
      .poll(async () => (await client.users.retrieve(u.key)).role)
      .toBe(viewer);
  });

  it("should rename a user from their menu", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    await openMenu(u.name);
    await clickAndSettle("Rename");
    const name = uniqueName("renamed");
    commitTextEdit(await awaitTextEditingElement(), name);
    await expect.poll(async () => (await client.users.retrieve(u.key)).name).toBe(name);
  });

  it("should delete a user after confirming", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    await openMenu(u.name);
    await clickAndSettle("Delete");
    await screen.findByText(/deletes their password, API keys, provider accounts/);
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await expect.poll(async () => await deleted(u.key)).toBe(true);
  });

  const findMore = async (name: string): Promise<HTMLElement> =>
    await screen.findByRole("button", { name: `More actions for ${name}` });

  it("should give the focus back to the More button on Escape", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    const more = await findMore(u.name);
    more.focus();
    await act(async () => await userEvent.keyboard("{Enter}"));
    await screen.findByText("Delete");
    expect(document.activeElement).not.toBe(more);
    await act(async () => await userEvent.keyboard("{Escape}"));
    expect(screen.queryByText("Delete")).toBeNull();
    expect(document.activeElement).toBe(more);
  });

  it("should close the menu on a second click of the More button", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    const more = await findMore(u.name);
    // The table is wider than the default window, which then scrolls sideways, and a
    // click past the edge of the page closes no menu.
    const { innerWidth, innerHeight } = window;
    onTestFinished(async () => await page.viewport(innerWidth, innerHeight));
    await page.viewport(1280, 800);
    await act(async () => await userEvent.click(more));
    await screen.findByText("Delete");
    await act(async () => await userEvent.click(more));
    await waitFor(() => expect(screen.queryByText("Delete")).toBeNull());
    await act(async () => await userEvent.click(more));
    await screen.findByText("Delete");
  });

  it("should act on every selected user from the More button", async () => {
    const prefix = uniqueName("bulk");
    const a = await createUser("Operator", `${prefix}-a`);
    await createUser("Operator", `${prefix}-b`);
    await renderMembers();
    await search(prefix, 2);
    selectAll();
    const more = await findMore(a.name);
    await act(async () => await userEvent.click(more));
    await clickAndSettle("Delete");
    expect(
      await screen.findByText("Are you sure you want to delete 2 users?"),
    ).toBeTruthy();
  });

  it("should delete a user with only the keyboard", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    const more = await findMore(u.name);
    screen.getByPlaceholderText("Search users").focus();
    // the create button, the checkbox, the role, and the menu button
    for (let i = 0; i < 6 && document.activeElement !== more; i++)
      await act(async () => await userEvent.keyboard("{Tab}"));
    expect(document.activeElement).toBe(more);
    await act(async () => await userEvent.keyboard("{Enter}"));
    // typing in an open menu filters its items, and Enter picks the first match
    await screen.findByText("Delete");
    await act(async () => await userEvent.keyboard("delete{Enter}"));
    await screen.findByText(`Are you sure you want to delete ${u.name}?`);
    await act(async () => await userEvent.keyboard("{Control>}{Enter}{/Control}"));
    await expect.poll(async () => await deleted(u.key)).toBe(true);
  });

  it("should delete every selected user at once", async () => {
    const prefix = uniqueName("bulk");
    const a = await createUser("Operator", `${prefix}-a`);
    const b = await createUser("Operator", `${prefix}-b`);
    await renderMembers();
    await search(prefix, 2);
    selectAll();
    await openMenu(a.name);
    await confirmDelete();
    await expect.poll(async () => await deleted(a.key)).toBe(true);
    await expect.poll(async () => await deleted(b.key)).toBe(true);
  });

  it("should show the icon of each user's role", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    await search(u.name);
    await screen.findByText("Operator");
    expect(queryIcon(findButton("Operator"), "control")).toBeTruthy();
  });

  it("should offer only Delete for more than one user", async () => {
    const prefix = uniqueName("multi");
    const a = await createUser("Operator", `${prefix}-a`);
    await createUser("Operator", `${prefix}-b`);
    await renderMembers();
    await search(prefix, 2);
    selectAll();
    await openMenu(a.name);
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Manage sign-in")).toBeNull();
  });

  it("should open the sign-in of another user", async () => {
    const u = await createUser("Operator");
    const name = uniqueName("key");
    await client.auth.apiKeys.create({ subject: user.resourceID(u.key), name });
    await renderMembers();
    await search(u.name);
    await openMenu(u.name);
    await clickAndSettle("Manage sign-in");
    expect(await screen.findByText(name)).toBeTruthy();
  });

  it("should offer Register user only to a user who may create users", async () => {
    const u = await createUser("Operator");
    await renderMembers();
    expect(await screen.findByRole("button", { name: "Register user" })).toBeTruthy();
    cleanup();
    const limited = await createTestClientWithPolicy(client, {
      name: uniqueName("policy"),
      objects: [user.TYPE_RESOURCE_ID, access.role.TYPE_RESOURCE_ID],
      actions: ["retrieve"],
    });
    await awaitGranted(limited, user.TYPE_RESOURCE_ID, "retrieve");
    await renderMembers(limited);
    await search(u.name);
    expect(screen.queryByRole("button", { name: "Register user" })).toBeNull();
  });

  it("should not let anyone change the role of the root user or delete them", async () => {
    const root = (await client.users.retrieve({})).find((u) => u.rootUser);
    if (root == null) throw new Error("no root user");
    const { as } = await logInAsOwner();
    await renderMembers(as);
    await search(root.name);
    const line = screen.getByRole("option", { name: root.name });
    await openMenu(root.name);
    expect(await screen.findByText("Manage sign-in")).toBeTruthy();
    expect(screen.queryByText("Delete")).toBeNull();
    const picker = await within(line).findByRole("button", { name: /Owner/ });
    expect(picker.getAttribute("aria-disabled")).toBe("true");
  });

  describe("the logged-in user", () => {
    it("should not let the user change their own role", async () => {
      const { owner, as } = await logInAsOwner();
      await renderMembers(as);
      await search(owner.name);
      expect(await screen.findByText("You")).toBeTruthy();
      await screen.findByText("Owner");
      expect(findButton("Owner").getAttribute("aria-disabled")).toBe("true");
    });

    it("should not let the user delete themselves", async () => {
      const { owner, as } = await logInAsOwner();
      await renderMembers(as);
      await search(owner.name);
      await openMenu(owner.name);
      expect(await screen.findByText("Manage sign-in")).toBeTruthy();
      expect(screen.queryByText("Delete")).toBeNull();
    });

    it("should not let the user delete a selection that includes them", async () => {
      const username = uniqueName("owner");
      const { as } = await logInAsOwner(username);
      const peer = await createUser("Operator", `${username}-peer`);
      await renderMembers(as);
      await search(username, 2);
      await openMenu(peer.name);
      expect(await screen.findByText("Delete")).toBeTruthy();
      selectAll();
      await openMenu(peer.name);
      expect(await screen.findByText("Reload Console")).toBeTruthy();
      expect(screen.queryByText("Delete")).toBeNull();
    });
  });
});
