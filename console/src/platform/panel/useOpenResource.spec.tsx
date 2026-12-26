// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type project, resource, table } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { Status } from "@synnaxlabs/lyra/status";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Panel } from "@/platform/panel";
import { Session } from "@/session";
import {
  CaptureStatuses,
  createConsoleWrapper,
  resolveFocusedTab,
  selectTestProject,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const TABS: Panel.Tabs = {
  table: {
    title: "Table",
    Content: () => null,
    Name: () => null,
    Icon: Icon.Table,
    retrieveProject: async ({ client, key }) =>
      (await client.tables.retrieve({ key })).project,
  },
};

interface Harness {
  open: (id: resource.ID) => void;
  store: TestStore;
  /** The project selected in the session. */
  project: project.Key;
  statuses: () => Status.NotificationSpec[];
}

/** Renders the hook under a tab registry that knows the project of each table. */
const setup = async (): Promise<Harness> => {
  const { wrapper: Wrapper, store } = await createConsoleWrapper({ client });
  const project = await selectTestProject(store, client);
  let statuses: Status.NotificationSpec[] = [];
  const wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Wrapper>
      <Panel.RendererContext value={TABS}>{children}</Panel.RendererContext>
      <CaptureStatuses onStatuses={(s) => (statuses = s)} />
    </Wrapper>
  );
  const { result } = renderHook(() => Panel.useOpenResource(), { wrapper });
  return {
    open: (id) => result.current({ id }),
    store,
    project,
    statuses: () => statuses,
  };
};

describe("Panel.useOpenResource", () => {
  it("should open a resource of the selected project in place", async () => {
    const { open, store, project } = await setup();
    const { key } = await client.tables.create({ project, name: uniqueName("table") });
    act(() => open(table.resourceID(key)));
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(table.resourceID(key));
    expect(Session.Project.selectSelected(store.getState())).toEqual(project);
  });

  it("should select the project of a resource of another project first", async () => {
    const { open, store } = await setup();
    const other = await client.projects.create({ name: uniqueName("project") });
    const { key } = await client.tables.create({
      project: other.key,
      name: uniqueName("table"),
    });
    act(() => open(table.resourceID(key)));
    await waitFor(() =>
      expect(Session.Project.selectSelected(store.getState())).toEqual(other.key),
    );
    expect(store.getState()[Session.Link.SLICE_NAME].pending).toEqual({
      project: other.key,
      resource: table.resourceID(key),
    });
    // A tab here would link the panel of the old project to the resource.
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
  });

  it("should report a resource whose project cannot be retrieved", async () => {
    const { open, store, statuses } = await setup();
    act(() => open(table.resourceID(uuid.create())));
    await waitFor(() =>
      expect(statuses().map(({ message }) => message)).toEqual([
        "Failed to open resource",
      ]),
    );
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
  });

  it("opens the resource's resource ID as a tab", async () => {
    const { wrapper, store } = await createConsoleWrapper({ client });
    const project = await selectTestProject(store, client);
    const created = await client.tables.create({ project, name: uniqueName("table") });
    const { result } = renderHook(() => Panel.useOpenResource(), { wrapper });
    const id = table.resourceID(created.key);
    await act(async () => {
      result.current(resource.resourceZ.parse({ id, name: created.name }));
    });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(id);
  });

  it("opens a type that no project holds without retrieving the resource", async () => {
    const { wrapper: Wrapper, store } = await createConsoleWrapper({ client });
    await selectTestProject(store, client);
    let statuses: Status.NotificationSpec[] = [];
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Wrapper>
        {children}
        <CaptureStatuses onStatuses={(s) => (statuses = s)} />
      </Wrapper>
    );
    const { result } = renderHook(() => Panel.useOpenResource(), { wrapper });
    // The id references nothing on the Core, so any retrieval fails loudly.
    const id = table.resourceID(uuid.create());
    await act(async () => {
      result.current(resource.resourceZ.parse({ id, name: uniqueName("ghost") }));
    });
    const tab = await resolveFocusedTab(store, client);
    if (tab.variant !== "resource") throw new Error("expected a resource tab");
    expect(tab.resource).toEqual(id);
    expect(statuses).toEqual([]);
  });
});
