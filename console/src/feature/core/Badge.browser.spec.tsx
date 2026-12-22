// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { Menu } from "@synnaxlabs/lyra/menu";
import { binary } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { assert, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { userEvent } from "vitest/browser";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; coreSelectable?: boolean } => ({
  engine: "web",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/feature/core";
import {
  clickAccountBadge,
  clickCoreBadge,
  hoverCoreBadge,
} from "@/feature/core/testutil";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";
import {
  CONNECTION_PARAMS,
  createCore,
  createCoreState,
} from "@/session/core/testutil";
import {
  createConnectedConsoleWrapper,
  createConsoleWrapper,
  createStatusConsoleWrapper,
  renderWithConsole,
  UNLICENSED_STATUS,
} from "@/testutil";

const CORE_KEY = "core-key";

// A PNG file of one pixel.
const PICTURE = binary.bytesZ.parse(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
);

const createStateWithUser = (username: string) =>
  createCoreState([createCore("Local", { key: CORE_KEY, username })], CORE_KEY);

const UNREACHABLE: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  name: "Local",
  message: "Cannot reach Core",
  description: "Cannot reach Core at localhost:9090",
  details: { ...connection.DEFAULT_STATUS.details, reason: "unreachable" },
};

const AUTH_FAILED: connection.Status = {
  ...UNREACHABLE,
  message: "Failed to authenticate",
  details: { ...connection.DEFAULT_STATUS.details, reason: "auth" },
};

const INCOMPATIBLE: connection.Status = {
  ...UNREACHABLE,
  message: "Core version not supported",
  details: { ...connection.DEFAULT_STATUS.details, reason: "incompatible" },
};

describe("Core.Badge", () => {
  beforeEach(() => {
    mocks.engine = "web";
    mocks.coreSelectable = undefined;
  });

  it("should report disconnected when no Core connection exists", async () => {
    const { container } = await renderWithConsole(<Core.Badge />);
    hoverCoreBadge(container);
    expect((await screen.findAllByText("Disconnected")).length).toBeGreaterThan(0);
  });

  it("should report connected once the provider reaches the Core", async () => {
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    const { container } = render(<Core.Badge />, { wrapper });
    hoverCoreBadge(container);
    expect(await screen.findByText("Connected")).toBeTruthy();
  });

  it("should show why the connection failed in the tooltip", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: UNREACHABLE,
    });
    const { container } = render(<Core.Badge />, { wrapper });
    hoverCoreBadge(container);
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("Unreachable")).toBeTruthy();
    expect(within(tooltip).getByText("Local")).toBeTruthy();
    expect(
      within(tooltip).getByText("Cannot reach Core at localhost:9090"),
    ).toBeTruthy();
  });

  it("should show code in the description in the tooltip as code", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: { ...UNREACHABLE, description: "Cannot reach `localhost:9090`." },
    });
    const { container } = render(<Core.Badge />, { wrapper });
    hoverCoreBadge(container);
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText("localhost:9090").tagName).toBe("CODE");
  });

  it.each<[string, connection.Status]>([
    ["Unreachable", UNREACHABLE],
    ["Unlicensed", UNLICENSED_STATUS],
    ["Unauthenticated", AUTH_FAILED],
    ["Incompatible", INCOMPATIBLE],
  ])("should label the failed connection %s by its reason", async (label, status) => {
    const { wrapper } = await createStatusConsoleWrapper({ client: null, status });
    const { container } = render(<Core.Badge />, { wrapper });
    hoverCoreBadge(container);
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText(label)).toBeTruthy();
  });

  it("should show the initials of the logged-in user, and no name, in the trigger", async () => {
    const root = createTestClient();
    const viewer = await createTestClientWithRole(root, "Viewer");
    const { key } = await viewer.users.current.retrieve();
    await root.users.rename(key, "Maya Torres");
    const { wrapper } = await createConsoleWrapper({ client: viewer });
    const { container } = render(<Core.Badge />, { wrapper });
    expect(await screen.findByText("MT")).toBeTruthy();
    expect(within(container).queryByText("Maya Torres")).toBeNull();
  });

  it("should show who is logged in and their role in the account menu", async () => {
    const viewer = await createTestClientWithRole(createTestClient(), "Viewer");
    const { name } = await viewer.users.current.retrieve();
    const [{ username }] = await viewer.auth.passwords.retrieve();
    // a login clears the username that the session saved
    const { wrapper } = await createConsoleWrapper({
      client: viewer,
      preloadedState: createStateWithUser(""),
    });
    const { container } = render(<Core.Badge />, { wrapper });
    clickAccountBadge(container);
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(name)).toBeTruthy();
    expect(await within(dialog).findByText("Viewer")).toBeTruthy();
    expect(
      await within(dialog).findByText((_, el) =>
        el?.tagName === "SPAN" ? el.textContent === `${username} \u00b7 Viewer` : false,
      ),
    ).toBeTruthy();
  });

  it("should show the user's picture on the badge and in the account menu", async () => {
    const viewer = await createTestClientWithRole(createTestClient(), "Viewer");
    await viewer.avatars.set(PICTURE);
    const { wrapper } = await createConsoleWrapper({ client: viewer });
    const { container } = render(<Core.Badge />, { wrapper });
    await waitFor(() => expect(container.querySelector("img")).not.toBeNull());
    clickAccountBadge(container);
    const dialog = await screen.findByRole("dialog");
    await waitFor(() => expect(dialog.querySelector("img")).not.toBeNull());
  });

  it("should put the items it is given in the menu that each belongs to", async () => {
    const { container } = await renderWithConsole(
      <Core.Badge accountItems={<span>Profile</span>} coreItems={<span>About</span>} />,
    );
    clickAccountBadge(container);
    expect(await screen.findByText("Profile")).toBeTruthy();
    expect(screen.queryByText("About")).toBeNull();
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    clickCoreBadge(container);
    expect(await screen.findByText("About")).toBeTruthy();
  });

  it("should put the host of an IPv6 Core in brackets", async () => {
    const core = createCore("Local", { key: CORE_KEY, host: "::1" });
    const { container } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createCoreState([core], CORE_KEY),
    });
    clickCoreBadge(container);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(`[::1]:${core.port}`)).toBeTruthy();
  });

  it("should open the diagnostics dialog on click", async () => {
    const { container } = await renderWithConsole(<Core.Badge />);
    clickCoreBadge(container);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getAllByText("Disconnected").length).toBeGreaterThan(0);
  });

  it("should show server facts in the dialog once connected", async () => {
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    const { container } = render(<Core.Badge />, { wrapper });
    clickCoreBadge(container);
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("Connected");
    // The stream can report the connection before the check reports the version.
    expect(await within(dialog).findByText(/^Core v/)).toBeTruthy();
  });

  it("should show the copy button of the address on hover only", async () => {
    const { container } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    clickCoreBadge(container);
    const dialog = await screen.findByRole("dialog");
    const address = within(dialog).getByText(/^localhost:/);
    const button = address.parentElement?.querySelector("button");
    assert(button != null);
    expect(getComputedStyle(button).opacity).toBe("0");
    await userEvent.hover(address);
    await waitFor(() => expect(getComputedStyle(button).opacity).toBe("1"));
  });

  it("should close the dialog and open the connect modal from Edit connection", async () => {
    mocks.engine = "tauri";
    const { wrapper } = await createConsoleWrapper({
      client: null,
      preloadedState: createStateWithUser("Core-user"),
    });
    const { container } = render(
      <>
        <Core.Badge />
        <Modals.Stack />
      </>,
      { wrapper },
    );
    clickCoreBadge(container);
    fireEvent.click(await screen.findByText("Edit connection"));
    // "Save" is the edit-mode submit, so the modal opened on the active Core rather
    // than in create mode.
    expect(await screen.findByRole("button", { name: "Save" })).toBeTruthy();
    expect(screen.queryByText("Disconnect")).toBeNull();
  });

  it("should offer to edit the connection on the dev server", async () => {
    mocks.coreSelectable = true;
    const { container } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    clickCoreBadge(container);
    expect(await screen.findByText("Edit connection")).toBeTruthy();
  });

  it("should fit the whole Core menu while the Core is unreachable", async () => {
    mocks.coreSelectable = true;
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: {
        ...UNREACHABLE,
        details: {
          ...UNREACHABLE.details,
          error: new Error(
            "Cannot reach Local at localhost:9090. The server may be down, or it may use TLS",
          ),
          nodeVersion: "0.62.0",
        },
      },
      preloadedState: createStateWithUser("Core-user"),
    });
    const items = ["About", "Users", "Secrets", "Certificates", "License"];
    const { container } = render(
      <Core.Badge
        coreItems={items.map((name) => (
          <Menu.Item key={name} itemKey={name}>
            {name}
          </Menu.Item>
        ))}
      />,
      { wrapper },
    );
    clickCoreBadge(container);
    const menu = await screen.findByRole("dialog");
    expect(within(menu).getByText("Disconnect")).toBeTruthy();
    // the height applies once the frame places the dialog
    await waitFor(() => expect(menu.scrollHeight).toBe(menu.clientHeight));
  });

  it("should not offer to edit the connection on a pinned dev server", async () => {
    mocks.coreSelectable = true;
    localStorage.setItem("synnax-dev-connection-port", "9090");
    onTestFinished(() => localStorage.removeItem("synnax-dev-connection-port"));
    const { container } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    clickCoreBadge(container);
    await screen.findByRole("dialog");
    expect(screen.queryByText("Edit connection")).toBeNull();
    expect(screen.queryByText("Disconnect")).toBeNull();
  });

  it("should not offer to edit the connection in a browser", async () => {
    const { container } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    clickCoreBadge(container);
    await screen.findByRole("dialog");
    expect(screen.queryByText("Edit connection")).toBeNull();
    expect(screen.queryByText("Disconnect")).toBeNull();
  });

  it("should log out of the active Core from the account menu", async () => {
    const { container, store } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    expect(Session.Core.selectSelectedKey(store.getState())).toBe(CORE_KEY);
    clickAccountBadge(container);
    fireEvent.click(await screen.findByText("Log out"));
    await waitFor(() =>
      expect(Session.Core.selectSelectedKey(store.getState())).toBeUndefined(),
    );
  });

  it("should end the session from Disconnect", async () => {
    mocks.engine = "tauri";
    const { container, store } = await renderWithConsole(<Core.Badge />, {
      preloadedState: createStateWithUser("Core-user"),
    });
    clickCoreBadge(container);
    fireEvent.click(await screen.findByText("Disconnect"));
    await waitFor(() =>
      expect(Session.Core.selectSelectedKey(store.getState())).toBeUndefined(),
    );
  });
});
