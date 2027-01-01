// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel, type project, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";
import {
  createConsoleWrapper,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const createPanel = async (project: project.Key): Promise<panel.Panel> =>
  await client.panels.create({
    name: uniqueName("panel"),
    project,
    root: { variant: "leaf", tabs: [] },
  });

describe("Panel.useOpenPending", () => {
  let store: TestStore;
  let old: panel.Panel;
  let pending: Session.Link.Pending;
  let messages: () => string[];

  // The window shows a panel of one project while a table of another project waits.
  beforeEach(async () => {
    const console = await createConsoleWrapper({ client });
    store = console.store;
    old = await createPanel(await selectTestProject(store, client));
    store.dispatch(Session.Panel.select({ key: old.key }));
    const { key: project } = await client.projects.create({
      name: uniqueName("project"),
    });
    const { key } = await client.tables.create({ project, name: uniqueName("table") });
    pending = { project, resource: table.resourceID(key) };
    const { result } = renderHook(
      () => {
        Panel.useOpenPending();
        return Status.useNotifications().statuses;
      },
      { wrapper: console.wrapper },
    );
    messages = () => result.current.map(({ message }) => message);
  });

  const selectPending = (): void =>
    act(() => {
      store.dispatch(Session.Link.setPending(pending));
      store.dispatch(Session.Project.select(pending.project));
    });

  it("should open the resource in the panel that the new project shows", async () => {
    const next = await createPanel(pending.project);
    selectPending();
    act(() => {
      store.dispatch(Session.Panel.select({ key: next.key }));
    });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(pending.resource);
    expect(Session.Panel.selectSelected(store.getState())).toEqual(next.key);
    expect(store.getState()[Session.Link.SLICE_NAME].pending).toBeNull();
    const { root } = await client.panels.retrieve(old.key);
    expect(panel.tabs(root)).toEqual([]);
  });

  it("should not flash the tab when the new project shows it in focus", async () => {
    const next = await createPanel(pending.project);
    const tab: panel.Tab = {
      variant: "resource",
      key: uuid.create(),
      resource: pending.resource,
    };
    await client.panels.dispatch(next.key, panel.insertTabs({ tabs: [tab] }));
    selectPending();
    act(() => {
      store.dispatch(Session.Panel.select({ key: next.key }));
      store.dispatch(
        Session.Panel.internalSelectTab({
          key: next.key,
          tabKey: tab.key,
          otherTabKeys: [tab.key],
        }),
      );
    });
    await waitFor(() =>
      expect(store.getState()[Session.Link.SLICE_NAME].pending).toBeNull(),
    );
    const win = Session.Panel.selectActiveWindow(store.getState());
    expect(win?.state.selected).toBe(next.key);
    expect(win?.state.flashing).toBeUndefined();
  });

  it("should bring the window back when it is minimized", async () => {
    const next = await createPanel(pending.project);
    act(() => {
      store.dispatch(Drift.setWindowMinimized({ value: true }));
    });
    const before = Drift.selectWindow(store.getState())?.focusCount ?? 0;
    selectPending();
    act(() => {
      store.dispatch(Session.Panel.select({ key: next.key }));
    });
    await resolveFocusedTab(store, client);
    const win = Drift.selectWindow(store.getState());
    expect(win?.minimized).toBe(false);
    expect(win?.focusCount).toBe(before + 1);
  });

  it("should wait while the window still shows a panel of the old project", async () => {
    const next = await createPanel(pending.project);
    selectPending();
    // The effect waits for this query, so a tab that opened too early shows after it.
    const { key: user } = await client.users.current.retrieve();
    await act(async () => {
      await client.panels.retrieve({ where: panel.visibleTo(pending.project, user) });
    });
    expect(store.getState()[Session.Link.SLICE_NAME].pending).toEqual(pending);
    act(() => {
      store.dispatch(Session.Panel.select({ key: next.key }));
    });
    await waitFor(() =>
      expect(store.getState()[Session.Link.SLICE_NAME].pending).toBeNull(),
    );
  });

  it("should create a panel in a project that has none", async () => {
    selectPending();
    act(() => {
      store.dispatch(Session.Panel.clearSelected({}));
    });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(pending.resource);
    const key = Session.Panel.selectSelected(store.getState());
    if (key == null) throw new Error("no panel selected");
    expect((await client.panels.retrieve(key)).project).toEqual(pending.project);
  });

  it("should report a failure and stop waiting", async () => {
    vi.spyOn(client.users.current, "retrieve").mockRejectedValueOnce(
      new Error("unreachable"),
    );
    selectPending();
    await waitFor(() => expect(messages()).toEqual(["Failed to open resource"]));
    expect(store.getState()[Session.Link.SLICE_NAME].pending).toBeNull();
  });
});
