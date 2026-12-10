// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeAll, describe, expect, it } from "vitest";

import { Settings } from "@/app/settings";
import { Core } from "@/feature/core";
import { Project } from "@/feature/project";
import { Session } from "@/session";
import { renderWithConsole } from "@/testutil";

beforeAll(Settings.TABS.settings.Content.preload);

const Guarded = (): ReactElement => {
  const [settingsOpen, setSettingsOpen] = Project.useSettingsOpen();
  return (
    <Project.Guard
      Settings={Settings.Splash}
      settingsOpen={settingsOpen}
      onSettingsOpenChange={setSettingsOpen}
      connectionMenu={<Core.Menu />}
    >
      <div>protected content</div>
    </Project.Guard>
  );
};

describe("Settings.Splash", () => {
  describe("Core menu", () => {
    const renderGuard = async () => {
      const rendered = await renderWithConsole(<Guarded />);
      act(() => {
        rendered.store.dispatch(Session.Core.select("LOCAL"));
      });
      return rendered;
    };

    const logOutFromMenu = async (): Promise<void> => {
      fireEvent.click(await screen.findByRole("button", { name: "Core menu" }));
      fireEvent.click(await screen.findByRole("button", { name: "Log out" }));
    };

    it("should log out of the Core from the splash", async () => {
      const { store } = await renderGuard();
      await logOutFromMenu();
      expect(Session.Core.selectSelected(store.getState())).toBeUndefined();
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
