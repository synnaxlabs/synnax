// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  type channel,
  type panel,
  type project,
  type Synnax,
  task,
  video,
} from "@synnaxlabs/client";
import {
  createTestClient,
  newVirtualChannel,
  TEST_CREDENTIALS,
} from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Channel, Project } from "@synnaxlabs/pluto";
import { aether } from "@synnaxlabs/pluto/ether";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

// The full-width top bar is macOS only, so the engine stays the sole variable
// across host platforms, Linux CI included.
await vi.hoisted(async () => {
  const { pinOS } = await import("@/testutil/pinOS");
  pinOS("macOS");
});

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import type { ReactNode } from "react";

import { Command } from "@/app/command";
import { item, mockMenus } from "@/app/menu/testutil";
import { Panel } from "@/app/panel";
import { Settings } from "@/app/settings";
import { Tree } from "@/app/tree";
import { Window } from "@/app/window";
import { createSiftEnvironment } from "@/feature/sift/testutil";
import { Modals } from "@/platform/modals";
import { createServerPanel, focusResource, focusTab } from "@/platform/panel/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { createTaskStatus, getControlsFrame } from "@/platform/task/testutil";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { Session } from "@/session";
import {
  clickAndSettle,
  type ConsolePreloadedState,
  createConsoleWrapper,
  findIconButton,
  getBySelector,
  getIconButton,
  installPortalRoot,
  openContextMenu,
  renderSuspended,
  renderWithConsole,
  resizePage,
  type TestStore,
} from "@/testutil";

// A cold import of the Settings tab can outlast the wait of a find query.
await Settings.TABS.settings.Content.preload();

const client: Synnax = createTestClient();

const PROJECT_KEY = "f5d0a5c8-5a1e-4b1f-9c0e-0b0c1d2e3f40";
const [[CORE_KEY, LOCAL]] = Object.entries(Session.Core.ZERO_SLICE_STATE.cores);

const withWorkspace = (projectKey: string = PROJECT_KEY): ConsolePreloadedState => ({
  [Session.Core.SLICE_NAME]: {
    ...Session.Core.ZERO_SLICE_STATE,
    // On the web, a Core with no login shows the login form in place of the workspace.
    cores: { [CORE_KEY]: { ...LOCAL, password: TEST_CREDENTIALS.password } },
    selected: CORE_KEY,
  },
  [Session.Project.SLICE_NAME]: {
    ...Session.Project.ZERO_SLICE_STATE,
    selected: projectKey,
  },
});

const WORKSPACE = ".console-main__workspace";
const RAIL = ".console-nav__bar.lyra--location-left";
const TOP_BAR = ".console-nav__bar.lyra--location-top";

const BASE_TITLE = "Synnax Console";

// A dev build version skips the update check.
const answerVersion = (cmd: string): unknown =>
  cmd === "plugin:app|version" ? "0.0.0" : undefined;

const setEngine = (engine: "web" | "tauri"): void => {
  mocks.engine = engine;
  if (engine !== "tauri") return;
  mockWindows(Drift.MAIN_WINDOW);
  mockIPC(answerVersion);
  onTestFinished(clearMocks);
};

const renderPrimary = async (engine: "web" | "tauri"): Promise<HTMLElement> => {
  setEngine(engine);
  const { container } = await renderWithConsole(<Window.Window />, {
    preloadedState: withWorkspace(),
    // No Core is connected, so the panel boundary catches the disconnect.
    onCaughtError: () => {},
  });
  const workspace = container.querySelector<HTMLElement>(WORKSPACE);
  assert(workspace != null);
  return workspace;
};

// Reads the query the tab title reads, so its text shows that the name has arrived.
const ProjectName = ({ projectKey }: { projectKey: project.Key }): ReactNode =>
  Project.useResult({ key: projectKey }).data?.name;

interface Connected {
  proj: project.Project;
  store: TestStore;
}

/** Renders the main window against the test Core with a new project selected. */
const renderConnected = async (engine: "web" | "tauri"): Promise<Connected> => {
  setEngine(engine);
  document.title = BASE_TITLE;
  const proj = await client.projects.create({ name: uniqueName("tab") });
  const { wrapper, store } = await createConsoleWrapper({
    client,
    preloadedState: withWorkspace(proj.key),
  });
  await renderSuspended(
    <>
      <Window.Window />
      <ProjectName projectKey={proj.key} />
    </>,
    { wrapper },
  );
  await screen.findAllByText(proj.name);
  return { proj, store };
};

const videoStateZ = z.looseObject({});

// The real worker of a video needs a canvas.
class VideoStub extends aether.Leaf<typeof videoStateZ> {
  static readonly TYPE = "video";
  override schema = videoStateZ;
}

const REGISTRY = { [VideoStub.TYPE]: VideoStub, ...POINTER_REGISTRY };

const WindowInPointer = inPointer(Window.Window);

const ChannelModal: Modals.Content<{ channelKey: channel.Key }, void> = ({
  channelKey,
}) => (
  <Modal.Frame aria-label="Pick a channel">
    <Channel.SelectSingle value={channelKey} onChange={vi.fn()} />
  </Modal.Frame>
);

const useChannelModal = Modals.create(ChannelModal);

const OpenChannelModal = ({ channelKey }: { channelKey: channel.Key }): ReactNode => {
  const open = useChannelModal();
  return <button onClick={() => open({ channelKey })}>Open modal</button>;
};

describe("Window in the main window", () => {
  installPortalRoot();

  describe("channel selects", () => {
    it("should open the channel menu in a toolbar and not in a modal", async () => {
      const ch = await newVirtualChannel(client);
      const proj = await client.projects.create({ name: uniqueName("select") });
      const { key } = await client.videos.create({
        project: proj.key,
        name: uniqueName("video"),
        channel: ch.key,
      });
      const { wrapper, store } = await createConsoleWrapper({
        client,
        preloadedState: withWorkspace(proj.key),
        additionalRegistry: REGISTRY,
      });
      await focusResource(client, store, video.resourceID(key), proj.key);
      store.dispatch(Session.Nav.showBottom({}));
      await renderSuspended(
        <Panel.Context>
          <Tree.Context>
            <WindowInPointer />
            <OpenChannelModal channelKey={ch.key} />
          </Tree.Context>
        </Panel.Context>,
        { wrapper },
      );
      const toolbar = await waitFor(() => {
        const el = document.querySelector<HTMLElement>(".console-video-toolbar");
        assert(el != null);
        return el;
      });
      fireEvent.contextMenu(await within(toolbar).findByText(ch.name));
      const menu = await screen.findByRole("menu");
      expect(await within(menu).findByText("Delete")).toBeTruthy();
      fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

      fireEvent.click(screen.getByText("Open modal"));
      const modal = await screen.findByRole("dialog", { name: "Pick a channel" });
      fireEvent.contextMenu(await within(modal).findByText(ch.name));
      await act(async () => {});
      expect(screen.queryByText("Delete")).toBeNull();
    });
  });

  // The whole window, so the spec fails for any cause that hides the button: the panel,
  // the editor, the controls, or something on top of them.
  it("should show the stop button of an Arc beside another view at 1440x900", async () => {
    await resizePage(1440, 900);
    const proj = await client.projects.create({ name: uniqueName("arc") });
    const { key } = await client.arcs.create({
      name: uniqueName("arc"),
      type: "automation",
      project: proj.key,
      source: { mode: "text", text: { raw: `// ${"a long line ".repeat(60)}` } },
    });
    const rck = await client.racks.create({
      name: uniqueName("a Driver with a long name"),
      integrations: ["arc"],
    });
    const tsk = await client.arcs.updateTask(key, { rack: rck.key });
    assert(tsk != null);
    // A task that runs an old config offers Redeploy, the widest form of the controls.
    await client.statuses.set(
      createTaskStatus({
        owner: task.resourceID(tsk.key),
        message: "The program runs on the Driver. ".repeat(30),
        details: { running: true, configHash: "old", rack: tsk.rack },
      }),
    );
    const tabKey = uuid.create();
    // The layout of the sample project.
    const root: panel.New["root"] = {
      variant: "split",
      direction: "x",
      size: 0.55,
      first: { variant: "leaf", tabs: [] },
      last: {
        variant: "leaf",
        tabs: [{ variant: "resource", key: tabKey, resource: arc.resourceID(key) }],
      },
    };
    const { key: panelKey } = await createServerPanel(client, root, proj.key);
    const { wrapper, store } = await createConsoleWrapper({
      client,
      preloadedState: withWorkspace(proj.key),
    });
    focusTab(store, panelKey, tabKey);
    // The test wrapper is 1280 by 800, so the window fills the page instead.
    const { container } = await renderSuspended(
      <div style={{ position: "fixed", inset: 0 }}>
        <Panel.Context>
          <Window.Window />
        </Panel.Context>
      </div>,
      { wrapper },
    );
    await findIconButton(container, "stop");
    await screen.findByRole("button", { name: "Redeploy" });
    const workspace = getBySelector(container, WORKSPACE).getBoundingClientRect();
    expect([workspace.width, workspace.height]).toEqual([1440, 900]);
    const controls = getControlsFrame(container);
    // Specs share the Core, so a device of another spec can notify over the controls. A
    // notification closes by itself, so the spec looks under the feed.
    const getHit = (x: number, y: number): Element | null =>
      document
        .elementsFromPoint(x, y)
        .find((el) => el.closest(".console-notifications") == null) ?? null;
    const expectStopInView = async (): Promise<void> => {
      // Redeploy slides in and pushes the button to its place.
      const moves = controls.getAnimations({ subtree: true });
      await act(async () => await Promise.allSettled(moves.map((m) => m.finished)));
      const stop = getIconButton(container, "stop");
      const { left, right, top, bottom } = stop.getBoundingClientRect();
      const bar = controls.getBoundingClientRect();
      expect(right).toBeLessThan(Math.min(bar.right, innerWidth));
      expect(bottom).toBeLessThan(Math.min(bar.bottom, innerHeight));
      // A few pixels in from each corner, past the radius.
      [left + 5, right - 5].forEach((x) =>
        [top + 5, bottom - 5].forEach((y) =>
          expect(stop.contains(getHit(x, y))).toBe(true),
        ),
      );
    };
    await expectStopInView();
    fireEvent.click(getBySelector(controls, ".console-task-status"));
    await waitFor(() =>
      expect(controls.classList).toContain("console-task-controls--expanded"),
    );
    await expectStopInView();
  });

  // A rail placed outside the grid silently loses its inset.
  it.each(["web", "tauri"] as const)(
    "should mount the top bar and the rail as workspace grid items on %s",
    async (engine) => {
      const workspace = await renderPrimary(engine);
      expect(workspace.querySelector(`:scope > ${TOP_BAR}`)).not.toBeNull();
      expect(workspace.querySelector(`:scope > ${RAIL}`)).not.toBeNull();
    },
  );

  it("should give the range menu of the search palette the items of the integrations", async () => {
    await createSiftEnvironment(client);
    const range = await createTestRange(client);
    await renderConnected("web");
    fireEvent.click(getBySelector<HTMLElement>(document, ".console-palette__btn"));
    const input = await waitFor(() =>
      getBySelector<HTMLInputElement>(document, ".console-palette__input input"),
    );
    fireEvent.change(input, { target: { value: range.name } });
    await openContextMenu(() => {
      const result = screen
        .getAllByRole("option")
        .find(({ textContent }) => textContent?.includes(range.name));
      assert(result != null);
      return result;
    });
    expect(
      await screen.findByRole("menuitem", { name: "Upload to Sift" }),
    ).toBeTruthy();
  });

  it("should span the top bar across the window on macOS desktop", async () => {
    const workspace = await renderPrimary("tauri");
    expect(workspace.classList).toContain("console--full-width-top");
  });

  it("should keep the top bar beside the rail in the browser", async () => {
    const workspace = await renderPrimary("web");
    expect(workspace.classList).not.toContain("console--full-width-top");
  });

  describe("browser tab title", () => {
    it("should start with the name of the selected project", async () => {
      const { proj } = await renderConnected("web");
      expect(document.title).toBe(`${proj.name} - ${BASE_TITLE}`);
    });

    it("should follow a rename of the selected project", async () => {
      const { proj } = await renderConnected("web");
      const name = uniqueName("renamed");
      await client.projects.rename(proj.key, name);
      await waitFor(() => expect(document.title).toBe(`${name} - ${BASE_TITLE}`));
    });

    it("should go back to the base title when the project closes", async () => {
      const { store } = await renderConnected("web");
      act(() => {
        store.dispatch(Session.Project.clearSelected());
      });
      expect(document.title).toBe(BASE_TITLE);
    });

    it("should not change on desktop", async () => {
      await renderConnected("tauri");
      expect(document.title).toBe(BASE_TITLE);
    });
  });

  describe("commands", () => {
    // Keys a person gave in Settings to a command that needs the workspace and to one
    // that does not.
    const KEYS = { component_import: ["Mod+Shift+Y"], theme_select: ["Mod+Shift+U"] };

    const press = (key: string): void => {
      const init = { key, code: `Key${key}`, ctrlKey: true, shiftKey: true };
      fireEvent.keyDown(document.body, init);
      fireEvent.keyUp(document.body, init);
    };

    /** Renders a window on macOS desktop, where it builds a menu bar. */
    const renderMenus = async (
      as: Synnax | null,
      preloadedState?: ConsolePreloadedState,
      label: string = Drift.MAIN_WINDOW,
    ) => {
      mocks.engine = "tauri";
      mockWindows(label);
      const menus = mockMenus(answerVersion);
      const { wrapper } = await createConsoleWrapper({
        client: as,
        preloadedState,
        bindings: Command.resolveBindings({ keys: KEYS }),
      });
      // The Console provides the renderers of its tabs, Settings among them.
      const { container } = await renderSuspended(
        <Panel.Context>
          <Window.Window />
        </Panel.Context>,
        { wrapper },
      );
      // The bar is ready once it names the shortcut sheet.
      await waitFor(() => item(menus.created(), "Show keyboard shortcuts"));
      const enabled = (text: string): boolean | undefined =>
        item(menus.created(), text).enabled;
      return { ...menus, container, enabled };
    };

    // Each other window shows the Secondary layout, which has a guard of its own.
    it.each([Drift.MAIN_WINDOW, "second"])(
      "should gray the commands that need a workspace on the login screen of %s",
      async (label) => {
        const { container, enabled } = await renderMenus(null, undefined, label);
        await waitFor(() => expect(enabled("Change color theme")).toBe(true));
        expect(container.querySelector(WORKSPACE)).toBeNull();
        expect(enabled("Import components")).toBe(false);
        expect(enabled("Open settings")).toBe(false);
      },
    );

    it("should run only the keys of commands that need no workspace on the login screen", async () => {
      await renderMenus(null);
      act(() => press("Y"));
      act(() => press("U"));
      expect(await screen.findByText("Color theme")).toBeTruthy();
      await act(async () => {});
      expect(screen.queryByText("Failed to import files")).toBeNull();
    });

    it("should gray the commands that need a workspace on the project splash", async () => {
      const { container, enabled } = await renderMenus(client, {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          selected: CORE_KEY,
        },
      });
      await waitFor(() => expect(enabled("Create project")).toBe(true));
      expect(container.querySelector(WORKSPACE)).toBeNull();
      expect(enabled("Import components")).toBe(false);
      expect(enabled("Open settings")).toBe(false);
    });

    it("should run both kinds of command once a project is open", async () => {
      const proj = await client.projects.create({ name: uniqueName("menu") });
      const { created, enabled } = await renderMenus(client, withWorkspace(proj.key));
      await waitFor(() => expect(enabled("Import components")).toBe(true));
      expect(enabled("Open settings")).toBe(true);
      expect(enabled("Change color theme")).toBe(true);
      await act(async () => item(created(), "Open settings").click?.());
      expect(await screen.findByRole("menuitem", { name: "Appearance" })).toBeTruthy();
      act(() => press("U"));
      expect(await screen.findByText("Color theme")).toBeTruthy();
    });

    const toggleSheet = (): void => {
      const init = { key: "/", code: "Slash", ctrlKey: true };
      fireEvent.keyDown(document.body, init);
      fireEvent.keyUp(document.body, init);
    };

    // The project stays selected when the guard shows the login screen again, as it
    // does after an auth error.
    it("should not offer to edit the shortcuts on the login screen", async () => {
      const { container } = await renderMenus(null, {
        [Session.Project.SLICE_NAME]: {
          ...Session.Project.ZERO_SLICE_STATE,
          selected: PROJECT_KEY,
        },
      });
      expect(container.querySelector(WORKSPACE)).toBeNull();
      act(toggleSheet);
      expect(await screen.findByPlaceholderText("Search shortcuts")).toBeTruthy();
      expect(screen.queryByText("Edit shortcuts")).toBeNull();
    });

    it("should edit the shortcuts from the shortcut sheet with no menu bar", async () => {
      setEngine("web");
      const proj = await client.projects.create({ name: uniqueName("sheet") });
      const { wrapper } = await createConsoleWrapper({
        client,
        preloadedState: withWorkspace(proj.key),
        bindings: Command.BINDINGS,
      });
      await renderSuspended(
        <Panel.Context>
          <Window.Window />
        </Panel.Context>,
        { wrapper },
      );
      expect(await screen.findByText("No panels open")).toBeTruthy();
      act(toggleSheet);
      await clickAndSettle("Edit shortcuts");
      expect(
        await screen.findByRole("heading", { name: "Keyboard shortcuts" }),
      ).toBeTruthy();
    });
  });
});
