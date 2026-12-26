// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, panel, project, user } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Haul } from "@synnaxlabs/lyra/haul";
import type { Status } from "@synnaxlabs/lyra/status";
import { dropHighlight } from "@synnaxlabs/lyra/styletest";
import { fireDragEvent } from "@synnaxlabs/lyra/testutil";
import { Mosaic, Panel as PPanel } from "@synnaxlabs/pluto";
import { color, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { Panel } from "@/feature/panel";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Command } from "@/platform/command";
import { Modals } from "@/platform/modals";
import { Panel as PlatformPanel } from "@/platform/panel";
import { createPanelWrapper } from "@/platform/panel/testutil";
import { findModalButton } from "@/platform/tree/testutil";
import { Session } from "@/session";
import {
  CaptureStatuses,
  type CaptureStatusesProps,
  countEditableText,
  getIconButton,
  HaulProvider,
  openSubmenu,
  type TestStore,
} from "@/testutil";

const client = createTestClient();

const createTab = (): panel.Tab => ({
  variant: "view",
  key: uuid.create(),
  type: "t",
});

interface CreateProjectPanelProps extends Pick<panel.New, "icon" | "color" | "owner"> {
  name?: string;
  key?: panel.Key;
  tab?: panel.Tab;
}

const createProjectPanel = async (
  projectKey: project.Key,
  {
    name = "panel",
    key = uuid.create(),
    tab = createTab(),
    ...rest
  }: CreateProjectPanelProps = {},
): Promise<panel.Panel> =>
  await client.panels.create({
    key,
    ...rest,
    name: uniqueName(name),
    project: projectKey,
    root: { variant: "leaf", tabs: [tab] },
  });

/**
 * Nests the wrapper in the haul provider the app mounts through Pluto.Context, so a
 * pill drag resolves against the same redux-backed drag state as production.
 */
const withHaul = (Wrapper: FC<PropsWithChildren>): FC<PropsWithChildren> => {
  const HaulWrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Wrapper>
      <HaulProvider>{children}</HaulProvider>
    </Wrapper>
  );
  HaulWrapper.displayName = "HaulWrapper";
  return HaulWrapper;
};

const pillNames = (): (string | null)[] =>
  screen.getAllByRole("tab").map((tab) => tab.textContent);

// The strip's own order decides which panel is a neighbor, so the row is read back
// from the rendered pills instead of assumed from creation order.
const BINDINGS = Command.createBindings(Panel.COMMANDS);

// A user who can read panels and projects but change nothing.
const createViewer = async () =>
  await createTestClientWithPolicy(client, {
    name: uuid.create(),
    objects: [
      panel.TYPE_RESOURCE_ID,
      project.TYPE_RESOURCE_ID,
      user.TYPE_RESOURCE_ID,
      access.role.TYPE_RESOURCE_ID,
      access.policy.TYPE_RESOURCE_ID,
    ],
    actions: ["retrieve"],
  });

const renderStrip = async (
  panels: panel.Panel[],
  projectKey: project.Key,
  onStatuses: CaptureStatusesProps["onStatuses"] = () => {},
): Promise<{ store: TestStore; row: panel.Panel[] }> => {
  const { wrapper, store } = await createPanelWrapper({
    client,
    project: projectKey,
    bindings: BINDINGS,
  });
  // Production's membership synchronizer reconciles the strip order before the user
  // can touch it; the harness mounts no synchronizer, so seed the order the same way.
  act(() => {
    store.dispatch(
      Session.Panel.reconcileOrder({
        panels: panels.map(({ key, name }) => ({ key, name })),
      }),
    );
  });
  await act(async () => {
    render(
      <>
        <Panel.Selector />
        <Modals.Stack />
        <CaptureStatuses onStatuses={onStatuses} />
      </>,
      { wrapper },
    );
  });
  await waitFor(() =>
    panels.forEach(({ name }) => expect(screen.getByText(name)).toBeTruthy()),
  );
  const row = screen
    .getAllByRole("tab")
    .map((pill) => panels.find(({ name }) => pill.textContent?.includes(name)))
    .filter((pan) => pan != null);
  expect(row).toHaveLength(panels.length);
  return { store, row };
};

const createProject = async (): Promise<project.Project> =>
  await client.projects.create({ name: uniqueName("project") });

const renamePanel = async (from: string, to: string): Promise<void> => {
  fireEvent.contextMenu(screen.getByText(from));
  fireEvent.click(await screen.findByText("Rename"));
  const field = screen.getByText(from);
  await waitFor(() => expect(field.getAttribute("contenteditable")).toBe("true"));
  field.innerText = to;
  await act(async () => {
    fireEvent.keyDown(field, { key: "Enter", code: "Enter" });
    fireEvent.blur(field);
  });
};

const deletePanel = async (pan: panel.Panel): Promise<void> => {
  fireEvent.contextMenu(screen.getByText(pan.name));
  fireEvent.click(await screen.findByText("Delete"));
  await screen.findByText(`Are you sure you want to delete ${pan.name}?`);
  await act(async () => {
    fireEvent.click(findModalButton("Delete"));
  });
};

// Stands in for the tab a mosaic drags: the same Pluto drag source and payload the
// mosaic's own tab uses, without mounting a mosaic and its renderer registry.
const DRAG_HANDLE = "drag the tab";

interface TabDragSourceProps {
  source: panel.Key;
  tab: panel.Tab;
}

const TabDragSource = ({ source, tab }: TabDragSourceProps): ReactElement => {
  const { startDrag, onDragEnd } = Mosaic.useDragTab();
  return (
    <button
      id="drag-source"
      onDragStart={(e) =>
        startDrag(e, tab.key, PPanel.createTabDragPayload(source, tab))
      }
      onDragEnd={onDragEnd}
    >
      {DRAG_HANDLE}
    </button>
  );
};

// A drag leaves a copy of its source in the haul layer for a moment. The copy is
// aria-hidden, so a role query finds only the source.
const dragSource = (): HTMLElement => screen.getByRole("button", { name: DRAG_HANDLE });

const CURSOR = { x: 1, y: 1 };

const fireDrop = (el: Element): void => fireDragEvent(el, "drop", CURSOR);

const fireDragOver = (el: Element): void => fireDragEvent(el, "dragOver", CURSOR);

describe("Panel.Selector", () => {
  beforeEach(() => {
    mocks.engine = "web";
  });

  it("should select a newly created panel", async () => {
    const { wrapper, store } = await createPanelWrapper({ client });
    await act(async () => {
      render(<Panel.Selector />, { wrapper });
    });
    // The strip suspends on the project's panel list, so nothing renders until it
    // resolves.
    const create = await screen.findByRole("button");
    expect(Session.Panel.selectSelected(store.getState())).toBeUndefined();
    await act(async () => {
      fireEvent.click(create);
    });
    const selected = Session.Panel.selectSelected(store.getState());
    expect(selected).toBeDefined();
    await waitFor(() => expect(screen.getByText("New panel")).toBeTruthy());
  });

  // The membership query answers in an order the user never chose; the session's
  // strip order is what the pills must follow.
  it("should render the pills in the session's strip order", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const alpha = await createProjectPanel(proj.key, { name: "alpha" });
    const bravo = await createProjectPanel(proj.key, { name: "bravo" });
    const { wrapper, store } = await createPanelWrapper({
      client,
      project: proj.key,
    });
    act(() => {
      store.dispatch(
        Session.Panel.reconcileOrder({
          panels: [
            { key: alpha.key, name: alpha.name },
            { key: bravo.key, name: bravo.name },
          ],
        }),
      );
      store.dispatch(Session.Panel.reorder({ key: bravo.key, index: 0 }));
    });
    await act(async () => {
      render(<Panel.Selector />, { wrapper });
    });
    await screen.findByText(alpha.name);
    await screen.findByText(bravo.name);
    expect(pillNames()).toEqual([bravo.name, alpha.name]);
  });

  // A panel the session has not reconciled yet must not displace the panels the
  // user ordered, however early it lands in the membership answer.
  it("should render a panel missing from the strip order last", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    // The membership answer arrives in key order, so the unreconciled panel takes
    // the lower key: a correct sort cannot pass by luck.
    const [lowKey, highKey] = [uuid.create(), uuid.create()].sort();
    const pending = await createProjectPanel(proj.key, {
      name: "pending",
      key: lowKey,
    });
    const known = await createProjectPanel(proj.key, { name: "known", key: highKey });
    const { wrapper, store } = await createPanelWrapper({
      client,
      project: proj.key,
    });
    act(() => {
      store.dispatch(
        Session.Panel.reconcileOrder({
          panels: [{ key: known.key, name: known.name }],
        }),
      );
    });
    await act(async () => {
      render(<Panel.Selector />, { wrapper });
    });
    await screen.findByText(pending.name);
    await screen.findByText(known.name);
    expect(pillNames()).toEqual([known.name, pending.name]);
  });

  // Pluto resolves the insertion slot and the slice applies the move; nothing else
  // proves the strip hands one to the other, so a mis-wired drop is invisible.
  it("should reorder the strip when a pill is dragged past the last slot", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const alpha = await createProjectPanel(proj.key, { name: "alpha" });
    const bravo = await createProjectPanel(proj.key, { name: "bravo" });
    const { wrapper, store } = await createPanelWrapper({
      client,
      project: proj.key,
    });
    act(() => {
      store.dispatch(
        Session.Panel.reconcileOrder({
          panels: [
            { key: alpha.key, name: alpha.name },
            { key: bravo.key, name: bravo.name },
          ],
        }),
      );
    });
    await act(async () => {
      render(<Panel.Selector />, { wrapper: withHaul(wrapper) });
    });
    await screen.findByText(alpha.name);
    await screen.findByText(bravo.name);
    expect(pillNames()).toEqual([alpha.name, bravo.name]);
    const [first, last] = screen.getAllByRole("tab");
    const end = last.getBoundingClientRect();
    act(() => {
      fireEvent.dragStart(first, { dataTransfer: new DataTransfer() });
      fireDragEvent(screen.getByRole("tablist"), "drop", {
        x: end.right + 1,
        y: end.top + end.height / 2,
      });
    });
    await waitFor(() => expect(pillNames()).toEqual([bravo.name, alpha.name]));
    expect(Session.Panel.selectOrder(store.getState())).toEqual([bravo.key, alpha.key]);
  });

  // The strip is the only destination a tab can reach without opening a second
  // window, so a pill has to accept a tab and the create button has to mint one.
  describe("tab drop", () => {
    const TABS: PlatformPanel.Tabs = {
      t: {
        title: "Probe",
        Content: () => null,
        Name: () => null,
        Icon: () => null,
        iconKey: "valve",
      },
    };

    interface Harness {
      store: TestStore;
      source: panel.Panel;
      tab: panel.Tab;
      others: panel.Panel[];
    }

    const createHarness = async (otherCount: number): Promise<Harness> => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const tab = createTab();
      const source = await createProjectPanel(projectKey, { tab });
      const others: panel.Panel[] = [];
      for (let i = 0; i < otherCount; i++)
        others.push(await createProjectPanel(projectKey));
      const { wrapper, store } = await createPanelWrapper({
        client,
        project: projectKey,
      });
      store.dispatch(Session.Panel.select({ key: source.key }));
      await act(async () => {
        render(
          <PlatformPanel.RendererContext value={TABS}>
            <Haul.Provider>
              <TabDragSource source={source.key} tab={tab} />
              <Panel.Selector />
            </Haul.Provider>
          </PlatformPanel.RendererContext>,
          { wrapper },
        );
      });
      await waitFor(() =>
        [source, ...others].forEach(({ name }) =>
          expect(screen.getByText(name)).toBeTruthy(),
        ),
      );
      return { store, source, tab, others };
    };

    const startDrag = async (): Promise<void> => {
      await act(async () => {
        fireEvent.dragStart(dragSource(), {
          dataTransfer: new DataTransfer(),
        });
      });
    };

    it("should move a tab dropped on a pill into that panel and follow it", async () => {
      const { store, source, tab, others } = await createHarness(1);
      const [destination] = others;
      await startDrag();
      await act(async () => {
        fireDrop(screen.getByText(destination.name));
      });
      await waitFor(async () => {
        const [srcDoc, dstDoc] = await Promise.all([
          client.panels.retrieve(source.key),
          client.panels.retrieve(destination.key),
        ]);
        expect(panel.findTab(dstDoc.root, tab.key)).toEqual(tab);
        expect(panel.findTab(srcDoc.root, tab.key)).toBeUndefined();
      });
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
      );
    });

    it("should mint a panel with the tab's icon for a tab dropped on create", async () => {
      const { store, source, tab } = await createHarness(0);
      await startDrag();
      await act(async () => {
        fireDrop(getIconButton(document.body, "add"));
      });
      await waitFor(() => {
        const selected = Session.Panel.selectSelected(store.getState());
        if (selected == null || selected === source.key)
          throw new Error("no minted panel selected");
      });
      const minted = Session.Panel.selectSelected(store.getState());
      await waitFor(async () => {
        const [srcDoc, mintedDoc] = await Promise.all([
          client.panels.retrieve(source.key),
          client.panels.retrieve(minted as panel.Key),
        ]);
        expect(panel.findTab(mintedDoc.root, tab.key)).toEqual(tab);
        expect(panel.findTab(srcDoc.root, tab.key)).toBeUndefined();
        expect(mintedDoc.icon).toEqual("valve");
      });
    });

    it("should number the panel of a dropped tab whose name is taken", async () => {
      const { store, source } = await createHarness(0);
      await client.panels.create({ name: "New panel", project: source.project });
      await screen.findByText("New panel");
      await startDrag();
      await act(async () => {
        fireDrop(getIconButton(document.body, "add"));
      });
      await screen.findByText("New panel 2");
      await waitFor(async () => {
        const minted = Session.Panel.selectSelected(store.getState());
        if (minted == null) throw new Error("no minted panel selected");
        expect((await client.panels.retrieve(minted)).name).toBe("New panel 2");
      });
    });

    it("should light the pills that can take the tab and not its own", async () => {
      const { source, others } = await createHarness(1);
      const [destination] = others;
      const pill = (name: string): Element =>
        screen.getByText(name).closest(".lyra-tabs__tab") as Element;
      await startDrag();
      expect(dropHighlight(pill(destination.name))).toBe("light");
      expect(dropHighlight(getIconButton(document.body, "add"))).toBe("light");
      expect(dropHighlight(pill(source.name))).toBe("none");
      fireEvent.dragEnter(pill(destination.name));
      await waitFor(() => expect(dropHighlight(pill(destination.name))).toBe("strong"));
    });

    it("should switch back to the source panel when the tab rests on its pill", async () => {
      const { store, source, others } = await createHarness(1);
      const [destination] = others;
      await startDrag();
      fireDragOver(screen.getByText(destination.name));
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
      );
      fireDragOver(screen.getByText(source.name));
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(source.key),
      );
    });

    it("should switch to a panel a dragged tab rests on", async () => {
      const { store, others } = await createHarness(1);
      const [destination] = others;
      await startDrag();
      fireDragOver(screen.getByText(destination.name));
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
      );
    });

    // The primary flow: rest on a pill to reach a panel, then drop into its mosaic.
    // The mosaic drop selects a tab, never a panel, so only the absence of a snap
    // back keeps the strip on the destination.
    it("should keep the panel it switched to when the drag lands in it", async () => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const tab = createTab();
      const source = await createProjectPanel(projectKey, { tab });
      const destination = await createProjectPanel(projectKey);
      const { wrapper, store } = await createPanelWrapper({
        client,
        project: projectKey,
      });
      store.dispatch(Session.Panel.select({ key: source.key }));
      await act(async () => {
        render(
          <Haul.Provider>
            <TabDragSource source={source.key} tab={tab} />
            <Panel.Selector />
            <PPanel.Suspended panelKey={destination.key}>
              <PPanel.Mosaic>{() => <div />}</PPanel.Mosaic>
            </PPanel.Suspended>
          </Haul.Provider>,
          { wrapper },
        );
      });
      await waitFor(() => expect(screen.getByText(destination.name)).toBeTruthy());
      const leaf = await waitFor(() => {
        const found = document.querySelector(".pluto-mosaic__leaf");
        if (found == null) throw new Error("destination mosaic never rendered");
        return found;
      });

      await startDrag();
      fireDragOver(screen.getByText(destination.name));
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
      );
      await act(async () => {
        fireDrop(leaf);
        fireEvent.dragEnd(dragSource(), {
          dataTransfer: new DataTransfer(),
        });
      });
      await waitFor(async () => {
        const dstDoc = await client.panels.retrieve(destination.key);
        expect(panel.findTab(dstDoc.root, tab.key)).toEqual(tab);
      });
      expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key);
    });

    it("should snap back to the source panel when the drag is cancelled", async () => {
      const { store, source, others } = await createHarness(1);
      const [destination] = others;
      await startDrag();
      fireDragOver(screen.getByText(destination.name));
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(destination.key),
      );
      await act(async () => {
        fireEvent.dragEnd(dragSource(), {
          dataTransfer: new DataTransfer(),
        });
      });
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(source.key),
      );
    });
  });

  describe("drafts", () => {
    it("should mark the user's drafts and hide the drafts of others", async () => {
      const proj = await client.projects.create({ name: uniqueName("project") });
      const me = (await client.users.current.retrieve()).key;
      const role = await createEmptyRole(client);
      const other = await client.users.create({
        name: "other",
        role: role.key,
      });
      const shared = await createProjectPanel(proj.key, { name: "shared" });
      const mine = await createProjectPanel(proj.key, { name: "mine", owner: me });
      const theirs = await createProjectPanel(proj.key, {
        name: "theirs",
        owner: other.key,
      });
      await renderStrip([shared, mine], proj.key);
      expect(screen.queryByText(theirs.name)).toBeNull();
      const pill = (name: string) =>
        screen.getAllByRole("tab").find((tab) => tab.textContent?.includes(name));
      expect(pill(mine.name)?.textContent).toContain("Draft");
      expect(pill(shared.name)?.textContent).not.toContain("Draft");
    });
  });

  describe("rename", () => {
    it("should refuse the name of another panel in any case", async () => {
      const proj = await createProject();
      const target = await createProjectPanel(proj.key, { name: "target" });
      const other = await createProjectPanel(proj.key, { name: "Other" });
      let texts: Pick<Status.NotificationSpec, "name" | "message" | "description">[] =
        [];
      await renderStrip([target, other], proj.key, (statuses) => {
        texts = statuses.map(({ name, message, description }) => ({
          name,
          message,
          description,
        }));
      });
      await renamePanel(target.name, other.name.toUpperCase());
      expect(texts).toEqual([
        {
          name: target.name,
          message: "Failed to rename panel",
          description: `A panel named "${other.name}" already exists.`,
        },
      ]);
      await waitFor(() => expect(screen.getByText(target.name)).toBeTruthy());
      expect((await client.panels.retrieve(target.key)).name).toBe(target.name);
    });

    it("should let a panel change the case of its own name", async () => {
      const proj = await createProject();
      const target = await createProjectPanel(proj.key, { name: "target" });
      await renderStrip([target], proj.key);
      const name = target.name.toUpperCase();
      await renamePanel(target.name, name);
      await waitFor(async () =>
        expect((await client.panels.retrieve(target.key)).name).toBe(name),
      );
    });
  });

  it("should number a new panel while another has the default name", async () => {
    const proj = await createProject();
    const { wrapper } = await createPanelWrapper({ client, project: proj.key });
    await act(async () => {
      render(<Panel.Selector />, { wrapper });
    });
    for (const name of ["New panel", "New panel 2", "New panel 3"]) {
      const [create] = (await screen.findAllByRole("button")).slice(-1);
      await act(async () => {
        fireEvent.click(create);
      });
      await waitFor(async () => {
        const panels = await client.panels.retrieve({ projects: [proj.key] });
        expect(panels.map((p) => p.name)).toContain(name);
      });
    }
  });

  // Deleting the selected panel hands the window to the panel beside it in the
  // strip, the way closing a browser tab does.
  describe("delete", () => {
    const createStrip = async (): Promise<{ store: TestStore; row: panel.Panel[] }> => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const panels = [
        await createProjectPanel(projectKey),
        await createProjectPanel(projectKey),
        await createProjectPanel(projectKey),
      ];
      return await renderStrip(panels, projectKey);
    };

    const select = async (store: TestStore, pan: panel.Panel): Promise<void> => {
      await act(async () => {
        fireEvent.click(screen.getByText(pan.name));
      });
      expect(Session.Panel.selectSelected(store.getState())).toEqual(pan.key);
    };

    // Each test visits the far end of the strip first, so the neighbor and the
    // most recently used panel are different panels.
    it("should select the panel to the right of the deleted one", async () => {
      const { store, row } = await createStrip();
      await select(store, row[2]);
      await select(store, row[0]);
      await deletePanel(row[0]);
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(row[1].key),
      );
    });

    it("should select the panel to the left when the deleted one was last", async () => {
      const { store, row } = await createStrip();
      await select(store, row[0]);
      await select(store, row[2]);
      await deletePanel(row[2]);
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(row[1].key),
      );
    });
  });

  describe("move to project", () => {
    const createStrip = async () => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const panels = [
        await createProjectPanel(projectKey),
        await createProjectPanel(projectKey),
      ];
      const to = await client.projects.create({ name: uniqueName("destination") });
      return { ...(await renderStrip(panels, projectKey)), to };
    };

    const pickProject = async (
      pan: panel.Panel,
      to: project.Project,
    ): Promise<void> => {
      fireEvent.contextMenu(screen.getByText(pan.name));
      const projects = await openSubmenu("Move to project");
      fireEvent.change(within(projects).getByPlaceholderText("Search projects..."), {
        target: { value: to.name },
      });
      fireEvent.click(await within(projects).findByText(to.name));
    };

    const moveTo = async (pan: panel.Panel, to: project.Project): Promise<void> => {
      await pickProject(pan, to);
      await waitFor(async () =>
        expect((await client.panels.retrieve(pan.key)).project).toEqual(to.key),
      );
    };

    it("should take a moved selected panel off the strip and select its neighbor", async () => {
      const { store, row, to } = await createStrip();
      await act(async () => {
        fireEvent.click(screen.getByText(row[0].name));
      });
      await moveTo(row[0], to);
      await waitFor(() => expect(screen.queryByText(row[0].name)).toBeNull());
      await waitFor(() =>
        expect(Session.Panel.selectSelected(store.getState())).toEqual(row[1].key),
      );
    });

    // A second window renders from the same store, so its state stands in for it.
    it("should take a moved panel out of another window that shows it", async () => {
      const { store, row, to } = await createStrip();
      act(() => {
        store.dispatch(Session.Panel.select({ key: row[0].key, windowKey: "other" }));
      });
      await moveTo(row[0], to);
      await waitFor(() =>
        expect(store.getState().panels.windows.other.selected).toEqual(row[1].key),
      );
      expect(store.getState().panels.windows.other.panels[row[0].key]).toBeUndefined();
    });

    it("should keep a panel on the strip and selected when its move fails", async () => {
      const { store, row, to } = await createStrip();
      await act(async () => {
        fireEvent.click(screen.getByText(row[0].name));
      });
      const send = vi
        .spyOn(client.batch, "send")
        .mockRejectedValueOnce(new Error("move refused"));
      onTestFinished(() => send.mockRestore());
      await pickProject(row[0], to);
      await waitFor(() => expect(send).toHaveBeenCalled());
      await act(async () => {});
      expect(screen.getByText(row[0].name)).toBeTruthy();
      expect(Session.Panel.selectSelected(store.getState())).toEqual(row[0].key);
      expect((await client.panels.retrieve(row[0].key)).project).not.toEqual(to.key);
    });

    it("should hide the item from a user who cannot edit the panel", async () => {
      const proj = await client.projects.create({ name: uniqueName("project") });
      await client.projects.create({ name: uniqueName("destination") });
      const pan = await createProjectPanel(proj.key);
      const viewer = await createViewer();
      // The item shows once two projects load. Loading them first leaves only the
      // permission to hide it.
      await viewer.projects.watch({ limit: 2 }).retrieve();
      const { wrapper } = await createPanelWrapper({
        client: viewer,
        project: proj.key,
      });
      await act(async () => {
        render(<Panel.Selector />, { wrapper });
      });
      fireEvent.contextMenu(await screen.findByText(pan.name));
      await screen.findByText("Reload Console");
      expect(screen.queryByText("Move to project")).toBeNull();
    });
  });

  describe("without create permission", () => {
    it("should offer no create button", async () => {
      const proj = await client.projects.create({
        name: uniqueName("project"),
      });
      const pan = await createProjectPanel(proj.key, { name: "alpha" });
      const viewer = await createViewer();
      const { wrapper } = await createPanelWrapper({
        client: viewer,
        project: proj.key,
      });
      await act(async () => {
        render(<Panel.Selector />, { wrapper });
      });
      await waitFor(() => expect(screen.getByText(pan.name)).toBeTruthy());
      expect(screen.queryByRole("button")).toBeNull();
      expect(countEditableText(PCSS.B(`tab-${pan.key}`))).toBe(0);
    });
  });

  describe("change icon", () => {
    const picker = (): HTMLElement | null =>
      screen.queryByRole("dialog", { name: "Panel icon" });

    const pillIcon = (pan: panel.Panel): SVGElement => {
      const pill = screen
        .getAllByRole("tab")
        .find((tab) => tab.textContent?.includes(pan.name));
      const svg = pill?.querySelector("svg");
      if (svg == null) throw new Error(`pill for ${pan.name} draws no icon`);
      return svg;
    };

    const openPickerOn = async (pan: panel.Panel): Promise<void> => {
      fireEvent.contextMenu(screen.getByText(pan.name));
      fireEvent.click(await screen.findByText("Change icon"));
      await waitFor(() => expect(picker()).not.toBeNull());
    };

    const openPicker = async (props: CreateProjectPanelProps = {}) => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const pan = await createProjectPanel(projectKey, props);
      await renderStrip([pan], projectKey);
      await openPickerOn(pan);
      return pan;
    };

    it("should draw the default panel icon on a pill with no icon", async () => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const pan = await createProjectPanel(projectKey);
      await renderStrip([pan], projectKey);
      expect(pillIcon(pan).classList).toContain("lyra-icon--panel");
    });

    it("should draw the picked icon on the pill and close the picker", async () => {
      const pan = await openPicker();
      await act(async () => {
        fireEvent.click(screen.getByLabelText("Valve"));
      });
      await waitFor(() =>
        expect(pillIcon(pan).classList).toContain("lyra-icon--valve"),
      );
      expect(picker()).toBeNull();
    });

    it("should tint the pill icon and keep the picker open on a color", async () => {
      const pan = await openPicker();
      const frame = picker();
      if (frame == null) throw new Error("the icon picker is not open");
      const [swatch] = within(frame).getAllByRole("button", { name: /^#[0-9a-f]+$/ });
      const [r, g, b] = color.construct(swatch.getAttribute("aria-label") ?? "");
      await act(async () => {
        fireEvent.click(swatch);
      });
      await waitFor(() =>
        expect(pillIcon(pan).style.getPropertyValue("--pluto-symbol-color")).toEqual(
          `${r}, ${g}, ${b}`,
        ),
      );
      expect(picker()).not.toBeNull();
    });

    it("should leave the selection alone on a click in another panel's picker", async () => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const panels = [
        await createProjectPanel(projectKey, { name: "alpha" }),
        await createProjectPanel(projectKey, { name: "bravo" }),
      ];
      const { store, row } = await renderStrip(panels, projectKey);
      await act(async () => {
        fireEvent.click(screen.getByText(row[0].name));
      });
      await openPickerOn(row[1]);
      await act(async () => {
        fireEvent.click(screen.getByRole("dialog", { name: "Panel icon" }));
      });
      expect(Session.Panel.selectSelected(store.getState())).toEqual(row[0].key);
    });

    it("should clear the icon and close the picker on Default", async () => {
      const pan = await openPicker({ icon: "valve" });
      await act(async () => {
        fireEvent.click(screen.getByLabelText("Default"));
      });
      await waitFor(() =>
        expect(pillIcon(pan).classList).toContain("lyra-icon--panel"),
      );
      expect(picker()).toBeNull();
      const stored = await client.panels.retrieve({ key: pan.key });
      expect(stored.icon).toBeUndefined();
    });

    it("should clear the color on Auto", async () => {
      const pan = await openPicker({ color: { type: "fixed", value: "#dc136c" } });
      await act(async () => {
        fireEvent.click(screen.getByLabelText("Auto"));
      });
      await waitFor(() =>
        expect(pillIcon(pan).style.getPropertyValue("--pluto-symbol-color")).toEqual(
          "",
        ),
      );
      const stored = await client.panels.retrieve({ key: pan.key });
      expect(stored.color).toBeUndefined();
    });

    it("should set a custom color once the custom picker closes", async () => {
      const pan = await openPicker();
      fireEvent.click(screen.getByLabelText("Custom color"));
      // With no color set, the picker opens on its Library tab.
      fireEvent.click(await screen.findByText("Custom"));
      fireEvent.change(await screen.findByLabelText("Hex"), {
        target: { value: "123456" },
      });
      expect(pillIcon(pan).style.getPropertyValue("--pluto-symbol-color")).toEqual("");
      // The first Escape leaves the field, and the second closes the custom picker.
      await act(async () => {
        fireEvent.keyDown(screen.getByLabelText("Hex"), {
          key: "Escape",
          code: "Escape",
        });
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      });
      await waitFor(() =>
        expect(pillIcon(pan).style.getPropertyValue("--pluto-symbol-color")).toEqual(
          "18, 52, 86",
        ),
      );
      expect(picker()).not.toBeNull();
      const stored = await client.panels.retrieve({ key: pan.key });
      expect(stored.color).toEqual({
        type: "fixed",
        value: color.construct("#123456"),
      });
    });

    it("should link the panel to a named color picked from a palette", async () => {
      const palette = await client.groups.create({
        scope: "color",
        name: uniqueName("palette"),
      });
      const named = await client.colors.create({
        name: uniqueName("color"),
        light: "#123456",
        group: palette.key,
      });
      const pan = await openPicker();
      fireEvent.click(screen.getByLabelText("Custom color"));
      fireEvent.click(await screen.findByRole("button", { name: named.name }));
      await waitFor(() =>
        expect(pillIcon(pan).style.getPropertyValue("--pluto-symbol-color")).toEqual(
          "18, 52, 86",
        ),
      );
      const stored = await client.panels.retrieve({ key: pan.key });
      expect(stored.color).toEqual({ type: "named", key: named.key });
    });

    it("should hide the item from a user who cannot edit the panel", async () => {
      const proj = await client.projects.create({ name: uniqueName("project") });
      const pan = await createProjectPanel(proj.key);
      const viewer = await createViewer();
      const { wrapper } = await createPanelWrapper({
        client: viewer,
        project: proj.key,
      });
      await act(async () => {
        render(<Panel.Selector />, { wrapper });
      });
      fireEvent.contextMenu(await screen.findByText(pan.name));
      await screen.findByText("Reload Console");
      expect(screen.queryByText("Change icon")).toBeNull();
    });

    it("should offer the edits of a draft to its owner without update access", async () => {
      const proj = await client.projects.create({ name: uniqueName("project") });
      const viewer = await createViewer();
      const me = (await viewer.users.current.retrieve()).key;
      const draft = await viewer.panels.create({
        name: uniqueName("draft"),
        project: proj.key,
        owner: me,
      });
      const { wrapper } = await createPanelWrapper({
        client: viewer,
        project: proj.key,
      });
      await act(async () => {
        render(<Panel.Selector />, { wrapper });
      });
      fireEvent.contextMenu(await screen.findByText(draft.name));
      expect(await screen.findByText("Change icon")).toBeTruthy();
      expect(screen.getByText("Rename")).toBeTruthy();
      expect(screen.getByText("Delete")).toBeTruthy();
    });
  });

  describe("open in new window", () => {
    // Waits on Delete so the menu is proven open before the window item is missed.
    const openPillMenu = async (): Promise<void> => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const pan = await createProjectPanel(projectKey);
      await renderStrip([pan], projectKey);
      fireEvent.contextMenu(screen.getByText(pan.name));
      await screen.findByText("Delete");
    };

    it("should offer Reload Console", async () => {
      await openPillMenu();
      expect(screen.getByText("Reload Console")).toBeTruthy();
    });

    it("should offer the panel in a second window in the tauri engine", async () => {
      mocks.engine = "tauri";
      await openPillMenu();
      expect(screen.getByText("Open in new window")).toBeTruthy();
    });

    it("should hide the item in the browser, which cannot open a window", async () => {
      await openPillMenu();
      expect(screen.queryByText("Open in new window")).toBeNull();
    });

    const openPillMenuBeside = async (onSelected: boolean): Promise<void> => {
      const { key: projectKey } = await client.projects.create({
        name: uniqueName("project"),
      });
      const panels = [
        await createProjectPanel(projectKey, { name: "alpha" }),
        await createProjectPanel(projectKey, { name: "bravo" }),
      ];
      const { row } = await renderStrip(panels, projectKey);
      await act(async () => {
        fireEvent.click(screen.getByText(row[0].name));
      });
      fireEvent.contextMenu(screen.getByText(row[onSelected ? 0 : 1].name));
      await screen.findByText("Open in new window");
    };

    it("should show the shortcut on the selected pill", async () => {
      mocks.engine = "tauri";
      await openPillMenuBeside(true);
      expect(screen.queryByLabelText("shortcut")).not.toBeNull();
    });

    it("should hide the shortcut on a pill that is not selected", async () => {
      mocks.engine = "tauri";
      await openPillMenuBeside(false);
      expect(screen.queryByLabelText("shortcut")).toBeNull();
    });
  });
});
