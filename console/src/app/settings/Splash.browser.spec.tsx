// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  createTestClient,
  createTestClientWithRole,
} from "@synnaxlabs/client/testutil";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Settings } from "@/app/settings";
import { Core } from "@/feature/core";
import { Project } from "@/feature/project";
import { Session } from "@/session";
import { createConsoleWrapper, renderWithConsole } from "@/testutil";

await Settings.TABS.settings.Content.preload();

const Guarded = (): ReactElement => {
  const [settingsOpen, setSettingsOpen] = Project.useSettingsOpen();
  return (
    <Project.Guard
      Settings={Settings.Splash}
      settingsOpen={settingsOpen}
      onSettingsOpenChange={setSettingsOpen}
      badge={
        <Core.Badge
          accountItems={<Settings.AccountItems onOpen={() => setSettingsOpen(true)} />}
          coreItems={<Settings.CoreItems onOpen={() => setSettingsOpen(true)} />}
        />
      }
    >
      <div>protected content</div>
    </Project.Guard>
  );
};

describe("Settings.Splash", () => {
  describe("badge", () => {
    const renderGuard = async () => {
      const rendered = await renderWithConsole(<Guarded />);
      act(() => {
        rendered.store.dispatch(Session.Core.select("LOCAL"));
      });
      return rendered;
    };

    const logOutFromMenu = async (): Promise<void> => {
      fireEvent.click(await screen.findByRole("button", { name: "Account menu" }));
      fireEvent.click(await screen.findByRole("menuitem", { name: "Log out" }));
    };

    it("should log out of the Core from the splash", async () => {
      const { store } = await renderGuard();
      await logOutFromMenu();
      expect(Session.Core.selectSelected(store.getState())).toBeUndefined();
    });

    it("should open Settings at the section of a menu item", async () => {
      await renderGuard();
      fireEvent.click(await screen.findByRole("button", { name: "Account menu" }));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: "Keyboard shortcuts" }),
      );
      // The name shows in the section list, then as the title of the open section.
      await waitFor(() =>
        expect(screen.getAllByText("Keyboard shortcuts")).toHaveLength(2),
      );
    });

    it("should switch the theme from the account menu", async () => {
      const { store } = await renderGuard();
      fireEvent.click(await screen.findByRole("button", { name: "Account menu" }));
      const item = await screen.findByRole("menuitem", { name: /^Switch to/ });
      const next = item.textContent.includes("light") ? "light" : "dark";
      fireEvent.click(item);
      expect(store.getState()[Session.Theme.SLICE_NAME].mode).toBe(next);
    });

    it("should hide the Core settings that a Viewer cannot use", async () => {
      const viewer = await createTestClientWithRole(createTestClient(), "Viewer");
      const { wrapper } = await createConsoleWrapper({ client: viewer });
      render(<Core.Badge coreItems={<Settings.CoreItems />} />, { wrapper });
      fireEvent.click(await screen.findByRole("button", { name: "Core menu" }));
      expect(await screen.findByRole("menuitem", { name: "About" })).toBeTruthy();
      expect(screen.queryByRole("menuitem", { name: "Users" })).toBeNull();
    });

    it("should log out of the Core from Settings", async () => {
      const { store } = await renderGuard();
      fireEvent.click(screen.getByRole("button", { name: "Settings" }));
      expect(await screen.findByRole("navigation", { name: "Settings" })).toBeDefined();
      await logOutFromMenu();
      expect(Session.Core.selectSelected(store.getState())).toBeUndefined();
    });
  });
});
