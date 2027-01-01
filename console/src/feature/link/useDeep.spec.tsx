// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type panel,
  type project,
  query,
  type resource,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { TimeSpan, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import type { UnlistenFn } from "@tauri-apps/api/event";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Link } from "@/feature/link";
import { Link as PlatformLink } from "@/platform/link";
import { Session } from "@/session";
import { CONNECTION_PARAMS } from "@/session/core/testutil";
import { createSessionConsoleWrapper, type TestStore } from "@/testutil";

const client = createTestClient();

const createPanel = async (projectKey: project.Key): Promise<panel.Panel> => {
  const sch = await client.schematics.create({
    name: uniqueName("schematic"),
    project: projectKey,
  });
  return await client.panels.create({
    key: uuid.create(),
    name: uniqueName("panel"),
    root: {
      variant: "leaf",
      tabs: [
        {
          variant: "resource",
          key: uuid.create(),
          resource: schematic.resourceID(sch.key),
        },
      ],
    },
    project: projectKey,
  });
};

interface Harness {
  handlers: Record<string, Mock<PlatformLink.Handler>>;
  deps: PlatformLink.Deps;
  openURL: (urls: string[]) => void;
}

/** @returns mocked link deps whose openURL opens links as the OS would. */
const createHarness = (overrides: Partial<PlatformLink.Deps> = {}): Harness => {
  const handlers: Record<string, Mock<PlatformLink.Handler>> = {
    schematic: vi.fn(async () => {}),
    range: vi.fn(async () => {}),
  };
  let openURL: (urls: string[]) => void = () => {};
  const onOpenURL = vi.fn(
    async (handler: (urls: string[]) => void): Promise<UnlistenFn> => {
      openURL = handler;
      return () => {};
    },
  );
  const deps: PlatformLink.Deps = {
    getCurrentURLs: async () => null,
    markHandled: () => {},
    onOpenURL,
    ...overrides,
  };
  return { handlers, deps, openURL: (urls) => openURL(urls) };
};

/** Waits until handler opens the resource with the key. */
const waitForOpen = async (handler: Mock, key: string): Promise<void> =>
  await waitFor(() =>
    expect(handler).toHaveBeenCalledWith(expect.objectContaining({ key })),
  );

/** Dispatches the action to store inside act. */
const dispatch = (store: TestStore, action: Parameters<TestStore["dispatch"]>[0]) =>
  act(() => {
    store.dispatch(action);
  });

/** Passes the time a link waits for the workspace to settle. */
const passSettleTimeout = async (): Promise<void> =>
  await act(async () => {
    vi.advanceTimersByTime(Number(TimeSpan.seconds(31).milliseconds));
  });

const PAGE = "https://core.example.com/console/";

const linkTo = (type: string, key: string): string => `${PAGE}?type=${type}&key=${key}`;

/** createPage returns a browser page whose address holds a link to id. */
const createPage = (id: resource.ID): PlatformLink.Page => {
  const location = { href: `${linkTo(id.type, id.key)}&tab=2` };
  const replaceState = (_: unknown, __: string, url?: string | URL | null): void => {
    if (url != null) location.href = url.toString();
  };
  return { location, history: { replaceState } };
};

const CORE_KEY = "local";

const createCoreState = (): Session.Core.SliceState => ({
  ...Session.Core.ZERO_SLICE_STATE,
  cores: {
    [CORE_KEY]: { key: CORE_KEY, name: "Local", ...CONNECTION_PARAMS },
  },
  order: [CORE_KEY],
  selected: CORE_KEY,
});

interface SettledHarness extends Harness {
  store: TestStore;
  settled: () => boolean;
  statuses: () => Status.NotificationSpec[];
  awaitingProject: () => boolean;
  activeClient: () => Client | null;
  projectKey: project.Key;
  panelKey: panel.Key | null;
}

interface SetupSettledOptions {
  deps?: Partial<PlatformLink.Deps>;
  /** Runs against the store before the hook mounts. */
  preMount?: (store: TestStore) => void;
  /** When false the project is created but left unselected. */
  projectSelected?: boolean;
  /** When false no panel is created or selected. */
  panelSelected?: boolean;
  /** When false no Core is selected, as before a login. */
  coreSelected?: boolean;
}

/**
 * Renders useDeep under a live Core with the real synchronizers, so settled reflects
 * production wiring. A created project and panel are selected by default, so every
 * readiness gate a spec does not drive itself is met. preMount runs against the store
 * before the hook mounts, letting a spec hold the workspace unsettled while the launch
 * link is handled.
 */
const setupSettled = async (
  options: SetupSettledOptions = {},
): Promise<SettledHarness> => {
  const {
    deps: depOverrides = {},
    preMount,
    projectSelected = true,
    panelSelected = true,
    coreSelected = true,
  } = options;
  const harness = createHarness(depOverrides);
  const { handlers, deps } = harness;
  const proj = await client.projects.create({
    name: uniqueName("proj"),
  });
  const doc = panelSelected ? await createPanel(proj.key) : null;
  const { wrapper: Console, store } = await createSessionConsoleWrapper({
    client: null,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...createCoreState(),
        selected: coreSelected ? CORE_KEY : undefined,
      },
    },
  });
  if (projectSelected) store.dispatch(Session.Project.select(proj.key));
  if (doc != null)
    store.dispatch(Session.Panel.select({ key: doc.key, windowKey: MAIN_WINDOW }));
  preMount?.(store);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Session.SettledProvider>{children}</Session.SettledProvider>
    </Console>
  );
  Wrapper.displayName = "SettledDeepWrapper";
  const { result } = renderHook(
    () => {
      Link.useDeep(handlers, deps);
      return {
        settled: Session.useSettled(),
        statuses: Status.useNotifications().statuses,
        awaitingProject: Session.Link.useSelectAwaitingProject(),
        client: Synnax.use(),
      };
    },
    { wrapper: Wrapper },
  );
  return {
    ...harness,
    store,
    settled: () => result.current.settled,
    statuses: () => result.current.statuses,
    awaitingProject: () => result.current.awaitingProject,
    activeClient: () => result.current.client,
    projectKey: proj.key,
    panelKey: doc?.key ?? null,
  };
};

describe("useDeep", () => {
  beforeEach(() => sessionStorage.clear());
  afterEach(() => vi.useRealTimers());

  it("should report a link that names no resource", async () => {
    const { handlers, openURL, settled, statuses } = await setupSettled();
    await waitFor(() => expect(settled()).toBe(true));
    openURL([`${PAGE}?tab=2`]);
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to open link",
          description: "A link must name a resource type and key.",
        }),
      ),
    );
    expect(handlers.range).not.toHaveBeenCalled();
  });

  it("should report a link to an unknown resource type", async () => {
    const { openURL, settled, statuses } = await setupSettled();
    await waitFor(() => expect(settled()).toBe(true));
    openURL([linkTo("widget", "w1")]);
    await waitFor(() =>
      expect(statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          message: "Failed to open link",
          description: 'Resource type "widget" is unknown to Synnax.',
        }),
      ),
    );
  });

  it("should hold a runtime link until the workspace settles", async () => {
    const { store, settled, openURL, handlers } = await setupSettled();
    await waitFor(() => expect(settled()).toBe(true));
    act(() => {
      store.dispatch(Session.Persist.beginSwap());
    });
    openURL([linkTo("range", "r1")]);
    await act(async () => {});
    expect(handlers.range).not.toHaveBeenCalled();
    act(() => {
      store.dispatch(Session.Persist.endSwap());
    });
    await waitForOpen(handlers.range, "r1");
  });

  it("should hold a launch link until the workspace settles", async () => {
    const { store, handlers } = await setupSettled({
      deps: { getCurrentURLs: async () => [linkTo("schematic", "s1")] },
      preMount: (pre) => pre.dispatch(Session.Persist.beginSwap()),
    });
    await act(async () => {});
    expect(handlers.schematic).not.toHaveBeenCalled();
    act(() => {
      store.dispatch(Session.Persist.endSwap());
    });
    await waitForOpen(handlers.schematic, "s1");
  });

  it("should invoke the handler only once the workspace has settled", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    let settledAtInvoke: boolean | null = null;
    h.handlers.range.mockImplementation(async () => {
      settledAtInvoke = h.settled();
    });
    dispatch(h.store, Session.Persist.beginSwap());
    h.openURL([linkTo("range", "r1")]);
    dispatch(h.store, Session.Persist.endSwap());
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(settledAtInvoke).toBe(true);
  });

  it("should hold every link fired while unsettled and release them together", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    h.openURL([linkTo("range", "r1")]);
    h.openURL([linkTo("schematic", "s1")]);
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    expect(h.handlers.schematic).not.toHaveBeenCalled();
    dispatch(h.store, Session.Persist.endSwap());
    await waitFor(() => {
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      );
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      );
    });
  });

  it("should not run a timed-out link when the workspace settles later", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL([linkTo("range", "r1")]);
    await act(async () => {});
    await passSettleTimeout();
    vi.useRealTimers();
    await act(async () => {});
    dispatch(h.store, Session.Persist.endSwap());
    await waitFor(() => expect(h.settled()).toBe(true));
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
  });

  it("should fail a link with an error status when the workspace never settles", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL([linkTo("range", "r1")]);
    await act(async () => {});
    await passSettleTimeout();
    vi.useRealTimers();
    await waitFor(() =>
      expect(h.statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: linkTo("range", "r1"),
          message: "Failed to open link",
          description: "Timed out waiting for the workspace to settle.",
        }),
      ),
    );
    expect(h.handlers.range).not.toHaveBeenCalled();
  });

  it("should not fail a link released before the settle timeout", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL([linkTo("range", "r1")]);
    await act(async () => {});
    dispatch(h.store, Session.Persist.endSwap());
    await act(async () => {});
    await passSettleTimeout();
    vi.useRealTimers();
    await waitForOpen(h.handlers.range, "r1");
    expect(h.statuses().some((s) => s.message.includes("Failed to open"))).toBe(false);
  });

  it("should hold a link fired after a settle cycle re-arms the wait", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    dispatch(h.store, Session.Persist.endSwap());
    await waitFor(() => expect(h.settled()).toBe(true));
    dispatch(h.store, Session.Persist.beginSwap());
    h.openURL([linkTo("range", "r2")]);
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    dispatch(h.store, Session.Persist.endSwap());
    await waitForOpen(h.handlers.range, "r2");
  });

  it("should hold a link until a project is selected", async () => {
    const h = await setupSettled({ projectSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL([linkTo("range", "r1")]);
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    dispatch(h.store, Session.Project.select(h.projectKey));
    await waitForOpen(h.handlers.range, "r1");
  });

  it("should flag the project wait only while a link waits on it", async () => {
    const h = await setupSettled({ projectSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    expect(h.awaitingProject()).toBe(false);
    h.openURL([linkTo("range", "r1")]);
    await waitFor(() => expect(h.awaitingProject()).toBe(true));
    dispatch(h.store, Session.Project.select(h.projectKey));
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(h.awaitingProject()).toBe(false);
  });

  it("should open a launch link that a reload cut short once a project is selected", async () => {
    const deps = { getCurrentURLs: async () => [linkTo("range", "r1")] };
    const first = await setupSettled({ projectSelected: false, deps });
    await waitFor(() => expect(first.awaitingProject()).toBe(true));
    const next = await setupSettled({ projectSelected: false, deps });
    await waitFor(() => expect(next.awaitingProject()).toBe(true));
    dispatch(next.store, Session.Project.select(next.projectKey));
    await waitForOpen(next.handlers.range, "r1");
  });

  it("should open a page address link on the page's Core", async () => {
    const page = createPage({ type: "schematic", key: "s1" });
    const h = await setupSettled({ deps: PlatformLink.createWebDeps(page) });
    await waitForOpen(h.handlers.schematic, "s1");
    await waitFor(() => expect(page.location.href).toBe(`${PAGE}?tab=2`));
  });

  it("should hold a page address link until a Core connects", async () => {
    const deps = PlatformLink.createWebDeps(createPage({ type: "range", key: "r1" }));
    const h = await setupSettled({ coreSelected: false, deps });
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    dispatch(h.store, Session.Core.select(CORE_KEY));
    await waitForOpen(h.handlers.range, "r1");
  });

  it("should not time out a page address link while the login fails", async () => {
    const page = createPage({ type: "range", key: "r1" });
    const link = page.location.href;
    const { markHandled } = PlatformLink.createWebDeps(page);
    const h = await setupSettled({
      deps: { markHandled },
      preMount: (pre) => {
        const { clusterKey: _, user: __, ...core } = createCoreState().cores[CORE_KEY];
        pre.dispatch(Session.Core.set({ ...core, password: "wrong" }));
      },
    });
    await waitFor(() =>
      expect(h.activeClient()?.connection.status.variant).toBe("error"),
    );
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL([link]);
    await act(async () => {});
    await passSettleTimeout();
    vi.useRealTimers();
    await act(async () => {});
    expect(h.statuses()).not.toContainEqual(
      expect.objectContaining({ message: "Failed to open link" }),
    );
    expect(h.handlers.range).not.toHaveBeenCalled();
    expect(page.location.href).toBe(link);
  });

  it("should hold a page address link until a project is selected", async () => {
    const deps = PlatformLink.createWebDeps(createPage({ type: "range", key: "r1" }));
    const h = await setupSettled({ projectSelected: false, deps });
    await waitFor(() => expect(h.awaitingProject()).toBe(true));
    expect(h.handlers.range).not.toHaveBeenCalled();
    dispatch(h.store, Session.Project.select(h.projectKey));
    await waitForOpen(h.handlers.range, "r1");
  });

  it("should hold a link until a panel is selected", async () => {
    const h = await setupSettled({ panelSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL([linkTo("schematic", "s1")]);
    await act(async () => {});
    expect(h.handlers.schematic).not.toHaveBeenCalled();
    const doc = await createPanel(h.projectKey);
    dispatch(h.store, Session.Panel.select({ key: doc.key, windowKey: MAIN_WINDOW }));
    await waitForOpen(h.handlers.schematic, "s1");
  });

  it("should warm the panel cache before the handler runs", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    const { panelKey } = h;
    assertDefined(panelKey);
    let live: boolean | null = null;
    h.handlers.range.mockImplementation(async ({ client: received }) => {
      live = query.isLive(received.panels.watch(panelKey).getCached());
    });
    h.openURL([linkTo("range", "r1")]);
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(live).toBe(true);
  });

  it("should hand the handler the active client", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL([linkTo("range", "r1")]);
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    const received = h.handlers.range.mock.calls[0][0].client;
    expect(received).toBe(h.activeClient());
  });
});
