// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { certificate, connection, user } from "@synnaxlabs/client";
import {
  CERTIFICATE,
  createTestClient,
  createTestClientWithPolicy,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { Access } from "@synnaxlabs/pluto";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Settings } from "@/app/settings";
import { renderSettings } from "@/app/settings/testutil";
import { renderPalette } from "@/feature/command/testutil";
import { answerAsService, json } from "@/feature/core/testutil";
import { findCommand } from "@/platform/command/testutil";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { Session } from "@/session";
import {
  awaitGranted,
  createConsoleWrapper,
  createTestClientWithGrants,
  renderHookWithConsole,
  renderLazy,
} from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

// Can read users and nothing else, so it can neither open tabs, read the license, nor
// manage users.
// Every grant check reads the role's policies, which awaitGranted caches, so the checks
// in each test answer on the first render.
const createLimitedClient = async () => {
  const limited = await createTestClientWithPolicy(client, {
    name: uniqueName("policy"),
    objects: [user.TYPE_RESOURCE_ID],
    actions: ["retrieve"],
  });
  await awaitGranted(limited, user.TYPE_RESOURCE_ID, "retrieve");
  return limited;
};

describe("Settings", () => {
  it("should open the page of each section", async () => {
    await renderSettings();
    const sections = ["Profile", "API keys", "Appearance", "Storage", "About"];
    const ofCore = [
      "Topology",
      "Replication",
      "Disk space",
      "Users",
      "Secrets",
      "Certificates",
      "License",
    ];
    for (const name of [...sections, ...ofCore]) {
      fireEvent.click(await screen.findByRole("menuitem", { name }));
      expect(await screen.findByRole("heading", { name })).toBeTruthy();
    }
  });

  it("should hide the sections that a user cannot use", async () => {
    await renderSettings(await createLimitedClient());
    expect(await screen.findByRole("menuitem", { name: "Appearance" })).toBeTruthy();
    for (const name of [
      "Topology",
      "Replication",
      "License",
      "Disk space",
      "Users",
      "Secrets",
      "Certificates",
    ])
      expect(screen.queryByRole("menuitem", { name })).toBeNull();
  });

  it("should show the Core page to an administrator of a Core that is a service", async () => {
    answerAsService();
    await renderSettings(undefined, {
      ...connection.DEFAULT_STATUS,
      variant: "success",
      message: "Connected",
    });
    fireEvent.click(await screen.findByRole("menuitem", { name: "Core" }));
    expect(await screen.findByRole("heading", { name: "Core" })).toBeTruthy();
    expect(await screen.findByRole("button", { name: "Restart" })).toBeTruthy();
  });

  it("should hide the Core page of a Core that is no service", async () => {
    const { retrieve } = answerAsService({
      retrieve: () => json({ installation: null }),
    });
    await renderSettings();
    // The answers to both arrive before the check.
    expect(await screen.findByRole("menuitem", { name: "Users" })).toBeTruthy();
    await waitFor(() => expect(retrieve).toHaveBeenCalled());
    await act(async () => {});
    expect(screen.queryByRole("menuitem", { name: "Core" })).toBeNull();
  });

  it("should not ask for the service of the Core without its grant", async () => {
    const { retrieve } = answerAsService();
    await renderSettings(await createLimitedClient());
    expect(await screen.findByRole("menuitem", { name: "Appearance" })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Core" })).toBeNull();
    expect(retrieve).not.toHaveBeenCalled();
  });

  it("should show Certificates and not Secrets to a user who can read only certificates", async () => {
    const reader = await createTestClientWithGrants(client, {
      retrieve: [certificate.TYPE_RESOURCE_ID],
    });
    await awaitGranted(reader, certificate.TYPE_RESOURCE_ID, "retrieve");
    await renderSettings(reader);
    expect(await screen.findByRole("menuitem", { name: "Certificates" })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Secrets" })).toBeNull();
  });

  it("should show the Certificates page for a certificate that uses a secret", async () => {
    const c = await client.certificates.create({
      name: uniqueName("certificate"),
      source: "stored",
      ...CERTIFICATE,
    });
    assert(c.source === "stored" && c.privateKey != null);
    const privateKey = await client.secrets.retrieve(c.privateKey);
    try {
      const { wrapper } = await renderSettings();
      const pick = renderHook(() => Session.Nav.useSelectItem("settings"), { wrapper });
      fireEvent.click(await screen.findByRole("menuitem", { name: "Secrets" }));
      const item = await screen.findByRole("option", { name: privateKey.name });
      const count = await within(item).findByText("Used by 1");
      await act(async () => {
        fireEvent.click(count);
      });
      const dialog = await screen.findByRole("dialog");
      fireEvent.click(await within(dialog).findByText(c.name));
      expect(await screen.findByRole("heading", { name: "Certificates" })).toBeTruthy();
      const picked = await screen.findByRole("option", { name: c.name });
      await waitFor(() => expect(picked.getAttribute("aria-selected")).toBe("true"));
      // The page consumes the pick, so a later visit selects nothing.
      await waitFor(() => expect(pick.result.current).toBeUndefined());
    } finally {
      await client.certificates.delete(c.key);
      await client.secrets.delete(c.privateKey);
    }
  });

  it.each([
    ["License", "Show license info"],
    ["Disk space", "Show disk space"],
  ])("should show the %s page when %s runs", async (section, command) => {
    const existing = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: uuid.create(), type: "other" }],
    });
    const { wrapper, store } = await createPanelWrapper({
      client,
      panelKey: existing.key,
    });
    await primePanel(wrapper, existing.key);
    const { Content } = Settings.TABS.settings;
    await renderLazy(<Content />, { wrapper });
    expect(await screen.findByRole("heading", { name: "Profile" })).toBeTruthy();
    const { openCommandPalette, selectCommand } = await renderPalette({
      commands: Settings.COMMANDS,
      client,
      store,
    });
    await openCommandPalette();
    await selectCommand(command);
    expect(await screen.findByRole("heading", { name: section })).toBeTruthy();
  });

  it.each([
    ["Show license info", "a license grant"],
    ["Show disk space", "a grant to read samples"],
  ])("should withhold %s without %s", async (command) => {
    const gate = findCommand(Settings.COMMANDS, command).useVisible;
    assertDefined(gate);
    // The user grant resolves through the same query, so the gate has answered too.
    const { result } = await renderHookWithConsole(
      () => ({
        visible: gate(),
        loaded: Access.useRetrieveGranted(user.TYPE_RESOURCE_ID),
      }),
      { client: await createLimitedClient() },
    );
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });

  it("should offer the gear and Open settings to a Viewer", async () => {
    const viewer = await roles.get("Viewer");
    const { wrapper } = await createConsoleWrapper({ client: viewer });
    render(<Settings.Button />, { wrapper });
    expect(await screen.findByRole("button", { name: "Settings" })).toBeTruthy();
    const { openCommandPalette } = await renderPalette({
      commands: Settings.COMMANDS,
      client: viewer,
    });
    await openCommandPalette();
    expect(await screen.findByText("Open settings")).toBeTruthy();
  });
});
