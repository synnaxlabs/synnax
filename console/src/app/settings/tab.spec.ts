// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel } from "@synnaxlabs/client";
import {
  type BuiltinRole,
  createTestClient,
  RoleClients,
} from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import { uuid } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type PropsWithChildren } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Settings } from "@/app/settings";
import { Page } from "@/platform/page";
import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  primePanel,
} from "@/platform/panel/testutil";
import { Session } from "@/session";

const client = createTestClient();
const roles = new RoleClients(client);

const settingsTabs = (root: panel.Node): panel.Tab[] => {
  if (root.variant !== "leaf") throw new Error("expected a single-leaf root");
  return root.tabs.filter((tab) => tab.variant === "view" && tab.type === "settings");
};

describe("Settings.useOpen", () => {
  // Renders in a project with one shared panel and a live list of the user's drafts.
  const setup = async () => {
    const me = (await client.users.current.retrieve()).key;
    const shared = await createServerPanel(client, {
      variant: "leaf",
      tabs: [{ variant: "view", key: uuid.create(), type: "other" }],
    });
    const proj = shared.project;
    if (proj == null) throw new Error("expected a project");
    const { wrapper: base, store } = await createPanelWrapper({
      client,
      project: proj,
      panelKey: shared.key,
    });
    await primePanel(base, shared.key);
    // Stands in for the strip, which keeps the list live.
    const visible = client.panels.watch({ where: panel.visibleTo(proj, me) });
    onTestFinished(visible.onChange(() => {}));
    await visible.retrieve();
    const drafts = async () =>
      await client.panels.retrieve({ projects: [proj], owners: [me] });
    const wrapper = ({ children }: PropsWithChildren) =>
      createElement(
        base,
        null,
        createElement(Panel.RendererContext, { value: Settings.TABS }, children),
      );
    return { shared, wrapper, store, drafts };
  };

  it("should open one Settings tab in a draft, however often it runs", async () => {
    const { shared, wrapper, store, drafts } = await setup();
    const { result } = renderHook(() => Settings.useOpen(), { wrapper });
    await act(async () => result.current());
    await waitFor(async () => expect(await drafts()).toHaveLength(1));
    await act(async () => result.current());
    const [draft] = await drafts();
    expect(await drafts()).toHaveLength(1);
    expect(draft).toMatchObject({ name: "Settings", icon: "gear" });
    expect(settingsTabs(draft.root)).toHaveLength(1);
    expect(Session.Panel.selectSelected(store.getState())).toBe(draft.key);
    expect(settingsTabs((await client.panels.retrieve(shared.key)).root)).toEqual([]);
  });

  it("should flash its tab only when the page already shows the section", async () => {
    const { wrapper, store, drafts } = await setup();
    const createSection = (key: string): Page.Section => ({
      key,
      name: key,
      icon: createElement(Icon.Settings),
      Content: () => null,
    });
    const sections = [
      createSection(Settings.LICENSE_SECTION),
      createSection(Settings.KEYBOARD_SECTION),
    ];
    const groups: Page.Group[] = [{ key: "all", name: "All", sections }];
    const withPage = ({ children }: PropsWithChildren) =>
      createElement(
        wrapper,
        null,
        createElement(Page.Frame, { page: "settings", name: "Settings", groups }),
        children,
      );
    // A hook per open, because the second click of a double click never flashes.
    const { result } = renderHook(
      () => ({
        page: Settings.useOpen(),
        license: Settings.useOpen(Settings.LICENSE_SECTION),
        keyboard: Settings.useOpen(Settings.KEYBOARD_SECTION),
        keyboardAgain: Settings.useOpen(Settings.KEYBOARD_SECTION),
      }),
      { wrapper: withPage },
    );
    const flashing = () =>
      Session.Panel.selectActiveWindow(store.getState())?.state.flashing?.tabKey;
    await act(async () => result.current.page());
    await waitFor(async () => expect(await drafts()).toHaveLength(1));
    const [draft] = await drafts();
    const [{ key }] = settingsTabs(draft.root);
    // The page shows its first section when the session holds none.
    await act(async () => result.current.license());
    expect(flashing()).toBe(key);
    await act(async () => result.current.keyboard());
    expect(flashing()).toBeUndefined();
    await act(async () => result.current.keyboardAgain());
    expect(flashing()).toBe(key);
  });

  it.each<BuiltinRole>(["Viewer", "Operator"])(
    "should open Settings in a draft for a %s, who can then delete it",
    async (role) => {
      const as = await roles.get(role);
      const me = (await as.users.current.retrieve()).key;
      const shared = await createServerPanel(client, {
        variant: "leaf",
        tabs: [{ variant: "view", key: uuid.create(), type: "other" }],
      });
      const proj = shared.project;
      if (proj == null) throw new Error("expected a project");
      const { wrapper } = await createPanelWrapper({
        client: as,
        project: proj,
        panelKey: shared.key,
      });
      await primePanel(wrapper, shared.key);
      const drafts = async () =>
        await as.panels.retrieve({ projects: [proj], owners: [me] });
      const { result } = renderHook(() => Settings.useOpen(), { wrapper });
      await act(async () => result.current());
      const [draft] = await waitFor(async () => {
        const found = await drafts();
        expect(found).toHaveLength(1);
        return found;
      });
      expect(settingsTabs(draft.root)).toHaveLength(1);
      await as.panels.delete(draft.key);
      expect(await drafts()).toEqual([]);
    },
  );
});
