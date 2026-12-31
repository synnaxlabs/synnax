// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { user } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { answerMethods } from "@/platform/core/testutil";
import { findButton, openModal, pressEnterIn } from "@/platform/modals/testutil";
import { User } from "@/platform/user";
import { createConsoleWrapper, createTestClientWithGrants } from "@/testutil";

describe("User.useRegisterModal", () => {
  it("should disable the Register button when no Core is connected", async () => {
    await openModal(User.useRegisterModal);
    await screen.findByText("Username");
    expect(findButton("Register").className).toContain("lyra--disabled");
  });

  it("should keep the modal open and ask for a name when it is empty", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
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
    await waitFor(() => expect(screen.queryByText("Username")).toBeNull());
    expect(screen.queryByText("Password")).toBeNull();
  });

  it("should show None in the optional login fields", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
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
    await screen.findByText("Username");
    fireEvent.click(await screen.findByText("Select role"));
    await screen.findAllByText(role.name);
    expect(screen.queryByText("Name is required")).toBeNull();
  });

  it.each(["Username", "Password"])(
    "should submit when Enter is pressed in %s",
    async (label) => {
      await openModal(User.useRegisterModal, { client: createTestClient() });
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
    await pressEnterIn(await screen.findByLabelText(/^Username/));
    expect(screen.queryByText("Name is required")).toBeNull();
  });

  it("should mark only the name and the role as required", async () => {
    await openModal(User.useRegisterModal);
    await screen.findByText("Username");
    const marked = screen
      .getAllByText("*")
      .map((mark) => mark.closest("label")?.textContent);
    expect(marked).toEqual(["Name *", "Role *"]);
  });

  it("should reject a username with no password", async () => {
    const client = createTestClient();
    await openModal(User.useRegisterModal, { client });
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

  it("should register with a name and a role, then open the login dialog", async () => {
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    const name = uniqueName("user");
    await openModal(User.useRegisterModal, { client });
    fireEvent.change(await screen.findByLabelText(/^Name/), {
      target: { value: name },
    });
    fireEvent.click(await screen.findByText("Select role"));
    const [roleItem] = await screen.findAllByText(role.name);
    fireEvent.click(roleItem);
    fireEvent.click(findButton("Register"));

    await screen.findByText("No API keys");
    expect(screen.queryByLabelText(/^Name/)).toBeNull();
    await screen.findByText("Create password");
    const users = await client.users.retrieve({});
    const created = users.find((u) => u.name === name);
    if (created == null) throw new Error("user not created");
    expect(
      await client.auth.passwords.retrieve({
        subjects: [user.resourceID(created.key)],
      }),
    ).toHaveLength(0);
  });

  it("should register the user with the selected role and close the modal", async () => {
    const client = createTestClient();
    const [role] = await client.access.roles.retrieve({ limit: 1 });
    expect(role).toBeDefined();
    const username = uniqueName("user");

    await openModal(User.useRegisterModal, { client });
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

    const [p] = await client.auth.passwords.retrieve({ usernames: [username] });
    const created = await client.users.retrieve(p.subject.key);
    expect(created.name).toEqual("Ada Lovelace");
    expect(created.role).toEqual(role.key);
  });
});

describe("User.useRegisterGranted", () => {
  const renderGranted = async () => {
    const client = await createTestClientWithGrants(createTestClient(), {
      create: [user.TYPE_RESOURCE_ID],
    });
    const { wrapper } = await createConsoleWrapper({ client });
    return renderHook(() => User.useRegisterGranted(), { wrapper });
  };

  it("should let a create-only role register when the Core refuses passwords", async () => {
    answerMethods(["api_key"]);
    const { result } = await renderGranted();
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should need update and delete to register when the Core accepts passwords", async () => {
    const { result } = await renderGranted();
    await waitFor(() => expect(result.current).toBe(false));
  });
});
