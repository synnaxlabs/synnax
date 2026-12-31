// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth, type Synnax, user } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Access } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Core } from "@/platform/core";
import { answerMethods } from "@/platform/core/testutil";
import { findButton, openModal, pressEnterIn } from "@/platform/modals/testutil";
import { User } from "@/platform/user";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  type Grants,
} from "@/testutil";

const pickPassword = async (): Promise<void> =>
  void fireEvent.click(await screen.findByText("Set a password"));

const pickRole = async (name: string): Promise<void> => {
  fireEvent.click(await screen.findByText("Select role"));
  const [roleItem] = await screen.findAllByText(name);
  fireEvent.click(roleItem);
};

const passwordsOf = async (client: Synnax, name: string) => {
  const created = (await client.users.retrieve({})).find((u) => u.name === name);
  if (created == null) throw new Error("user not created");
  const id = user.resourceID(created.key);
  return {
    id,
    passwords: await client.auth.passwords.retrieve({ subjects: [id] }),
    invites: await client.auth.oidc.invites.retrieve([id]),
  };
};

describe("User.useRegisterModal", () => {
  it("should disable the Register button when no Core is connected", async () => {
    await openModal(User.useRegisterModal);
    await screen.findByText("Role");
    expect(findButton("Register").className).toContain("lyra--disabled");
  });

  it("should keep the modal open and ask for a name when it is empty", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    await screen.findByText("Username");
    await waitFor(() =>
      expect(findButton("Register").className).not.toContain("lyra--disabled"),
    );
    fireEvent.click(findButton("Register"));
    await waitFor(() => expect(screen.getByText("Name is required")).toBeTruthy());
    expect(screen.queryByText("Password is required")).toBeNull();
    expect(screen.getByText("Username")).toBeTruthy();
  });

  it("should hide the login fields when the Core rejects passwords", async () => {
    answerMethods(["oidc"]);
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await screen.findByText("Role");
    await waitFor(() => expect(screen.queryByText("Set a password")).toBeNull());
    expect(screen.queryByText("Username")).toBeNull();
    expect(screen.queryByText("Password")).toBeNull();
  });

  it("should show None in the optional login fields", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    const username = await screen.findByLabelText<HTMLInputElement>(/^Username/);
    expect(username.placeholder).toEqual("None");
    expect(screen.getByLabelText<HTMLInputElement>(/^Password/).placeholder).toEqual(
      "None",
    );
    expect(screen.getByLabelText<HTMLInputElement>(/^Name/).placeholder).toEqual(
      "Full name",
    );
  });

  it("should keep a password manager from filling the viewer's own login", async () => {
    await openModal(User.useRegisterModal, { client: createTestClient() });
    await pickPassword();
    const username = await screen.findByLabelText<HTMLInputElement>(/^Username/);
    const password = screen.getByLabelText<HTMLInputElement>(/^Password/);
    expect([username.name, username.autocomplete]).toEqual(["username", "username"]);
    expect([password.name, password.autocomplete]).toEqual([
      "password",
      "new-password",
    ]);
    expect(username.form).not.toBeNull();
    expect(password.form).toBe(username.form);
  });

  it("should open the role list without submitting the form", async () => {
    const client = createTestClient();
    // The list shows one page, and other specs create roles.
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    await screen.findByText("Username");
    fireEvent.click(await screen.findByText("Select role"));
    await screen.findAllByText(role.name);
    expect(screen.queryByText("Name is required")).toBeNull();
  });

  it.each(["Username", "Password"])(
    "should submit when Enter is pressed in %s",
    async (label) => {
      await openModal(User.useRegisterModal, { client: createTestClient() });
      await pickPassword();
      const field = await screen.findByLabelText(new RegExp(`^${label}`));
      await waitFor(() =>
        expect(findButton("Register").className).not.toContain("lyra--disabled"),
      );
      await pressEnterIn(field);
      await screen.findByText("Name is required");
    },
  );

  it("should not submit on Enter when no Core is connected", async () => {
    await openModal(User.useRegisterModal);
    await pickPassword();
    await pressEnterIn(await screen.findByLabelText(/^Username/));
    expect(screen.queryByText("Name is required")).toBeNull();
  });

  it("should mark only the name and the role as required", async () => {
    await openModal(User.useRegisterModal);
    await pickPassword();
    await screen.findByText("Username");
    const marked = screen
      .getAllByText("*")
      .map((mark) => mark.closest("label")?.textContent);
    expect(marked).toEqual(["Name *", "Role *"]);
  });

  it("should reject a username with no password", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    fireEvent.change(await screen.findByLabelText(/^Username/), {
      target: { value: "ada" },
    });
    fireEvent.click(findButton("Register"));
    await screen.findByText("Password is required");
    expect(screen.queryByText("Username is required")).toBeNull();
  });

  it("should reject a password with no username", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    fireEvent.change(await screen.findByLabelText(/^Password/), {
      target: { value: "synnax-password" },
    });
    fireEvent.click(findButton("Register"));
    await screen.findByText("Username is required");
    expect(screen.queryByText("Password is required")).toBeNull();
  });

  it("should show the password rule, then the limit that a password breaks", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    await screen.findByText("Use 15 to 256 characters");
    fireEvent.change(await screen.findByLabelText(/^Password/), {
      target: { value: "short" },
    });
    fireEvent.click(findButton("Register"));
    await screen.findByText("Password must be at least 15 characters long");
  });

  it("should show a bad username on its field and never show the password", async () => {
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    const name = uniqueName("user");
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    fireEvent.change(await screen.findByLabelText(/^Name/), {
      target: { value: name },
    });
    fireEvent.change(screen.getByLabelText(/^Username/), {
      target: { value: "bad name" },
    });
    fireEvent.change(screen.getByLabelText(/^Password/), {
      target: { value: "made-up-password" },
    });
    fireEvent.click(await screen.findByText("Select role"));
    const [roleItem] = await screen.findAllByText(role.name);
    fireEvent.click(roleItem);
    fireEvent.click(findButton("Register"));
    await screen.findByText(/^Username must not contain spaces/);
    expect(document.body.textContent).not.toContain("made-up-password");
    const users = await client.users.retrieve({});
    expect(users.filter((u) => u.name === name)).toHaveLength(0);
  });

  it.each([
    ["accepts passwords", ["password", "api_key"]],
    ["accepts only providers", ["oidc"]],
  ])("should register and show an invite when the Core %s", async (_, methods) => {
    answerMethods(methods);
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    const name = uniqueName("user");
    await openModal(User.useRegisterModal, { client });
    fireEvent.change(await screen.findByLabelText(/^Name/), {
      target: { value: name },
    });
    await pickRole(role.name);
    fireEvent.click(findButton("Register"));
    const code = await screen.findByText(/^syi_/);
    expect(screen.queryByLabelText(/^Name/)).toBeNull();
    const { passwords, invites } = await passwordsOf(client, name);
    expect(passwords).toHaveLength(0);
    expect(invites).toHaveLength(1);
    // the code that shows is the one that logs the person in
    await auth.redeemInviteWithPassword(auth.createTokenlessClient(client.params), {
      token: code.textContent,
      credentials: { username: uniqueName("ada"), password: "synnax-password" },
    });
  });

  it("should drop a typed password when the user picks an invite", async () => {
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    const name = uniqueName("user");
    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    fireEvent.change(await screen.findByLabelText(/^Name/), {
      target: { value: name },
    });
    fireEvent.change(await screen.findByLabelText(/^Password/), {
      target: { value: "short" },
    });
    await pickRole(role.name);
    fireEvent.click(await screen.findByText("Send an invite"));
    fireEvent.click(findButton("Register"));
    await screen.findByText(/^syi_/);
    expect((await passwordsOf(client, name)).passwords).toHaveLength(0);
  });

  it("should register the user with the selected role and close the modal", async () => {
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    expect(role).toBeDefined();
    const username = uniqueName("user");

    await openModal(User.useRegisterModal, { client });
    await pickPassword();
    await screen.findByText("Username");
    fireEvent.change(screen.getByLabelText(/^Name/), {
      target: { value: "Ada Lovelace" },
    });
    fireEvent.change(screen.getByLabelText(/^Username/), {
      target: { value: username },
    });
    fireEvent.change(screen.getByLabelText(/^Password/), {
      target: { value: "synnax-password" },
    });
    fireEvent.click(await screen.findByText("Select role"));
    const [roleItem] = await screen.findAllByText(role.name);
    fireEvent.click(roleItem);

    fireEvent.click(findButton("Register"));
    await screen.findByText("No API keys");
    expect(screen.queryByText(/^syi_/)).toBeNull();

    const [p] = await client.auth.passwords.retrieve({ usernames: [username] });
    const created = await client.users.retrieve(p.subject.key);
    expect(created.name).toEqual("Ada Lovelace");
    expect(created.role).toEqual(role.key);
  });
});

describe("User.useRegisterGranted", () => {
  const renderGranted = async (grants: Grants) => {
    const client = await createTestClientWithGrants(createTestClient(), grants);
    const { wrapper } = await createConsoleWrapper({ client });
    return renderHook(
      () => ({
        granted: User.useRegisterGranted(),
        // the answers that the grant rests on, so a spec can wait for them
        create: Access.useCreateGranted(user.TYPE_RESOURCE_ID),
        methods: Core.useAcceptedMethods(client.params),
      }),
      { wrapper },
    );
  };
  const create = [user.TYPE_RESOURCE_ID];
  const update = [user.TYPE_RESOURCE_ID];

  it("should let a create-only role register when the Core takes no login", async () => {
    answerMethods(["api_key"]);
    const { result } = await renderGranted({ create });
    await waitFor(() => expect(result.current.granted).toBe(true));
  });

  it("should need update to register when the Core accepts only providers", async () => {
    answerMethods(["oidc"]);
    const { result } = await renderGranted({ create });
    await waitFor(() =>
      expect(result.current).toEqual({
        granted: false,
        create: true,
        methods: { password: false, oidc: true },
      }),
    );
  });

  it("should let a role with create and update register an invited user", async () => {
    answerMethods(["oidc"]);
    const { result } = await renderGranted({ create, update });
    await waitFor(() => expect(result.current.granted).toBe(true));
  });

  it("should need delete to register when the Core accepts passwords", async () => {
    const { result } = await renderGranted({ create, update });
    await waitFor(() => expect(result.current.create).toBe(true));
    expect(result.current.granted).toBe(false);
  });
});
