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
import { createTestClient, testCoreAddress } from "@synnaxlabs/client/testutil";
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
import { Core as PlatformCore } from "@/platform/core";
import { Link as PlatformLink } from "@/platform/link";
import { Session } from "@/session";
import {
  createSessionConsoleWrapper,
  renderHookWithConsole,
  type TestStore,
  withSelectedProject,
} from "@/testutil";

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
  connect: ReturnType<typeof vi.fn>;
  handlers: Record<string, ReturnType<typeof vi.fn>>;
  deps: PlatformLink.Deps;
  openURL: (urls: string[]) => void;
}

const setup = async (overrides: Partial<PlatformLink.Deps> = {}): Promise<Harness> => {
  const resolved = client;
  const connect = vi.fn(async () => resolved);
  const handlers = {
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
  // A preloaded project and panel selection meets the readiness gates up front. The
  // harness has no client, so the panel retrieve before placement is a no-op.
  await renderHookWithConsole(() => Link.useDeep(connect, handlers, deps), {
    preloadedState: withSelectedProject(uuid.create(), {
      [Session.Panel.SLICE_NAME]: {
        ...Session.Panel.ZERO_SLICE_STATE,
        windows: {
          [MAIN_WINDOW]: {
            ...Session.Panel.ZERO_WINDOW_STATE,
            selected: uuid.create(),
          },
        },
      },
    }),
  });
  return { connect, handlers, deps, openURL: (urls) => openURL(urls) };
};

const PAGE = "https://core.example.com/console/";

/** createPage returns a browser page whose address holds a web link to id. */
const createPage = (id: resource.ID): PlatformLink.Page => {
  const location = { href: `${PAGE}?type=${id.type}&key=${id.key}&tab=2` };
  const replaceState = (_: unknown, __: string, url?: string | URL | null): void => {
    if (url != null) location.href = url.toString();
  };
  return { location, history: { replaceState } };
};

const CORE_KEY = "local";
const OTHER_CORE_KEY = "other";
const THIRD_CORE_KEY = "third";

// All records reach the same live Core, so a Core switch in a spec connects for real
// while still changing the session's selected Core key.
const createCoreState = (): Session.Core.SliceState => ({
  ...Session.Core.ZERO_SLICE_STATE,
  cores: {
    [CORE_KEY]: {
      key: CORE_KEY,
      name: "Local",
      ...testCoreAddress(),
      username: "synnax",
      password: "seldon",
      insecure: true,
      cnsa2: false,
    },
    [OTHER_CORE_KEY]: {
      key: OTHER_CORE_KEY,
      name: "Other",
      ...testCoreAddress(),
      username: "synnax",
      password: "seldon",
      insecure: true,
      cnsa2: false,
    },
    [THIRD_CORE_KEY]: {
      key: THIRD_CORE_KEY,
      name: "Third",
      ...testCoreAddress(),
      username: "synnax",
      password: "seldon",
      insecure: true,
      cnsa2: false,
    },
  },
  order: [CORE_KEY, OTHER_CORE_KEY, THIRD_CORE_KEY],
  selected: CORE_KEY,
});

interface SettledHarness extends Omit<Harness, "connect" | "handlers"> {
  connect: Mock<PlatformLink.Connect>;
  handlers: Record<string, Mock<PlatformLink.Handler>>;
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
  const resolved = client;
  const connect: Mock<PlatformLink.Connect> = vi.fn(async () => resolved);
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
    ...depOverrides,
  };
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
      Link.useDeep(connect, handlers, deps);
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
    connect,
    handlers,
    deps,
    openURL: (urls) => openURL(urls),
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

  it("should open a resource link the app was launched from", async () => {
    const { connect, handlers } = await setup({
      getCurrentURLs: async () => ["synnax://cluster/c1/schematic/s1"],
    });
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c1"));
    await waitFor(() =>
      expect(handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      ),
    );
  });

  it("should connect without placing a layout for a Core-only link", async () => {
    const { connect, handlers } = await setup({
      getCurrentURLs: async () => ["synnax://cluster/c1"],
    });
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c1"));
    expect(handlers.schematic).not.toHaveBeenCalled();
    expect(handlers.range).not.toHaveBeenCalled();
  });

  it("should route a link opened while the app is already running", async () => {
    const { connect, handlers, deps, openURL } = await setup();
    await waitFor(() => expect(deps.onOpenURL).toHaveBeenCalled());
    expect(connect).not.toHaveBeenCalled();
    openURL(["synnax://cluster/c2/range/r9"]);
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c2"));
    await waitFor(() =>
      expect(handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r9" }),
      ),
    );
  });

  describe("an invite link", () => {
    const CODE = "syi_code";
    const createLink = (address: string): string =>
      `${PlatformCore.DESKTOP_INVITE_PREFIX}?${address}#invite=${CODE}`;

    it("should refuse a Core that no saved record has", async () => {
      const { deps, openURL, store, statuses } = await setupSettled();
      await waitFor(() => expect(deps.onOpenURL).toHaveBeenCalled());
      const cores = Object.keys(store.getState()[Session.Core.SLICE_NAME].cores);
      openURL([createLink("host=invited.example.com&port=9443")]);
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            variant: "error",
            message: "Failed to open invite link",
            description: expect.stringContaining("invited.example.com:9443"),
          }),
        ),
      );
      expect(store.getState()[Session.Link.SLICE_NAME].invite).toBeNull();
      expect(Object.keys(store.getState()[Session.Core.SLICE_NAME].cores)).toEqual(
        cores,
      );
    });

    it("should fill in the code for the saved Core at its address", async () => {
      const { deps, openURL, store } = await setupSettled();
      await waitFor(() => expect(deps.onOpenURL).toHaveBeenCalled());
      const cores = Object.keys(store.getState()[Session.Core.SLICE_NAME].cores);
      const { host, port } = testCoreAddress();
      openURL([createLink(`host=${host}&port=${port}&insecure=true`)]);
      await waitFor(() =>
        expect(store.getState()[Session.Link.SLICE_NAME].invite).toEqual({
          core: CORE_KEY,
          code: CODE,
        }),
      );
      expect(Object.keys(store.getState()[Session.Core.SLICE_NAME].cores)).toEqual(
        cores,
      );
    });

    it("should report a link without a code and never name the link", async () => {
      const { deps, openURL, store, statuses } = await setupSettled();
      await waitFor(() => expect(deps.onOpenURL).toHaveBeenCalled());
      openURL(["synnax://invite?host=a&port=1#secret"]);
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            variant: "error",
            message: "Failed to open invite link",
            name: "",
          }),
        ),
      );
      expect(store.getState()[Session.Link.SLICE_NAME].invite).toBeNull();
    });
  });

  it("should not route a malformed link", async () => {
    const { connect } = await setup({
      getCurrentURLs: async () => ["not-a-synnax-link"],
    });
    await act(async () => {});
    expect(connect).not.toHaveBeenCalled();
  });

  it("should connect but place nothing for an unknown resource type", async () => {
    const { connect, handlers } = await setup({
      getCurrentURLs: async () => ["synnax://cluster/c1/widget/w1"],
    });
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c1"));
    expect(handlers.schematic).not.toHaveBeenCalled();
    expect(handlers.range).not.toHaveBeenCalled();
  });

  it("should hold a runtime link until the workspace settles", async () => {
    const { store, settled, openURL, connect, handlers } = await setupSettled();
    await waitFor(() => expect(settled()).toBe(true));
    act(() => {
      store.dispatch(Session.Persist.beginSwap());
    });
    openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c1"));
    await act(async () => {});
    expect(handlers.range).not.toHaveBeenCalled();
    act(() => {
      store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
  });

  it("should hold a launch link until the workspace settles", async () => {
    const { store, connect, handlers } = await setupSettled({
      deps: { getCurrentURLs: async () => ["synnax://cluster/c1/schematic/s1"] },
      preMount: (pre) => pre.dispatch(Session.Persist.beginSwap()),
    });
    await waitFor(() => expect(connect).toHaveBeenCalledWith("c1"));
    await act(async () => {});
    expect(handlers.schematic).not.toHaveBeenCalled();
    act(() => {
      store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      ),
    );
  });

  it("should invoke the handler only once the workspace has settled", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    let settledAtInvoke: boolean | null = null;
    h.handlers.range.mockImplementation(async () => {
      settledAtInvoke = h.settled();
    });
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(settledAtInvoke).toBe(true);
  });

  it("should hold every link fired while unsettled and release them together", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    h.openURL(["synnax://cluster/c1/schematic/s1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledTimes(2));
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    expect(h.handlers.schematic).not.toHaveBeenCalled();
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() => {
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      );
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      );
    });
  });

  it("should hold a link when connecting itself unsettles the workspace", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    // Models a Core switch: the client swap unsettles before connect resolves.
    h.connect.mockImplementation(async () => {
      h.store.dispatch(Session.Persist.beginSwap());
      return client;
    });
    h.openURL(["synnax://cluster/c2/schematic/s2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c2"));
    await act(async () => {});
    expect(h.handlers.schematic).not.toHaveBeenCalled();
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s2" }),
      ),
    );
  });

  it("should drop a held link superseded by a Core switch", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    // The second link switches Cores, so the provider swaps to a fresh client.
    h.connect.mockImplementation(async () => {
      h.store.dispatch(Session.Core.select(OTHER_CORE_KEY));
      return client;
    });
    h.openURL(["synnax://cluster/c2/schematic/s2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c2"));
    await act(async () => {});
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s2" }),
      ),
    );
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
  });

  it("should run only the latest of two links racing to different Cores", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    h.connect.mockImplementation(async () => {
      h.store.dispatch(Session.Core.select(OTHER_CORE_KEY));
      return client;
    });
    h.openURL(["synnax://cluster/c2/range/r2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c2"));
    await act(async () => {});
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r2" }),
      ),
    );
    await act(async () => {});
    expect(h.handlers.range).toHaveBeenCalledTimes(1);
  });

  it("should drop a held launch link superseded by a runtime Core switch", async () => {
    const h = await setupSettled({
      deps: { getCurrentURLs: async () => ["synnax://cluster/c1/range/r1"] },
      preMount: (pre) => pre.dispatch(Session.Persist.beginSwap()),
    });
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    h.connect.mockImplementation(async () => {
      h.store.dispatch(Session.Core.select(OTHER_CORE_KEY));
      return client;
    });
    h.openURL(["synnax://cluster/c2/schematic/s2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c2"));
    await act(async () => {});
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s2" }),
      ),
    );
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
  });

  it("should drop every link superseded by a later Core switch", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    const switchTo = (key: string) => async () => {
      h.store.dispatch(Session.Core.select(key));
      return client;
    };
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    h.connect.mockImplementation(switchTo(OTHER_CORE_KEY));
    h.openURL(["synnax://cluster/c2/schematic/s2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c2"));
    h.connect.mockImplementation(switchTo(THIRD_CORE_KEY));
    h.openURL(["synnax://cluster/c3/range/r3"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c3"));
    await act(async () => {});
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r3" }),
      ),
    );
    await act(async () => {});
    expect(h.handlers.range).toHaveBeenCalledTimes(1);
    expect(h.handlers.schematic).not.toHaveBeenCalled();
  });

  it("should not run a timed-out link when the workspace settles later", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await act(async () => {});
    expect(h.connect).toHaveBeenCalledWith("c1");
    await act(async () => {
      vi.advanceTimersByTime(Number(TimeSpan.seconds(31).milliseconds));
    });
    vi.useRealTimers();
    await act(async () => {});
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() => expect(h.settled()).toBe(true));
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
  });

  it("should fail a link with an error status when the workspace never settles", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await act(async () => {});
    expect(h.connect).toHaveBeenCalledWith("c1");
    await act(async () => {
      vi.advanceTimersByTime(Number(TimeSpan.seconds(31).milliseconds));
    });
    vi.useRealTimers();
    await waitFor(() =>
      expect(h.statuses()).toContainEqual(
        expect.objectContaining({
          variant: "error",
          name: "synnax://cluster/c1/range/r1",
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
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await act(async () => {});
    expect(h.connect).toHaveBeenCalledWith("c1");
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await act(async () => {});
    await act(async () => {
      vi.advanceTimersByTime(Number(TimeSpan.seconds(31).milliseconds));
    });
    vi.useRealTimers();
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
    expect(h.statuses().some((s) => s.message.includes("Failed to open"))).toBe(false);
  });

  it("should hold a link fired after a settle cycle re-arms the wait", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() => expect(h.settled()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Persist.beginSwap());
    });
    h.openURL(["synnax://cluster/c1/range/r2"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    act(() => {
      h.store.dispatch(Session.Persist.endSwap());
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r2" }),
      ),
    );
  });

  it("should hold a link until a project is selected", async () => {
    const h = await setupSettled({ projectSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    act(() => {
      h.store.dispatch(Session.Project.select(h.projectKey));
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
  });

  it("should flag the project wait only while a link waits on it", async () => {
    const h = await setupSettled({ projectSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    expect(h.awaitingProject()).toBe(false);
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.awaitingProject()).toBe(true));
    act(() => {
      h.store.dispatch(Session.Project.select(h.projectKey));
    });
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(h.awaitingProject()).toBe(false);
  });

  it("should open a launch link that a reload cut short once a project is selected", async () => {
    const deps = { getCurrentURLs: async () => ["synnax://cluster/c1/range/r1"] };
    const first = await setupSettled({ projectSelected: false, deps });
    await waitFor(() => expect(first.awaitingProject()).toBe(true));
    const next = await setupSettled({ projectSelected: false, deps });
    await waitFor(() => expect(next.awaitingProject()).toBe(true));
    act(() => {
      next.store.dispatch(Session.Project.select(next.projectKey));
    });
    await waitFor(() =>
      expect(next.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
  });

  it("should open a page address link on the page's Core", async () => {
    const page = createPage({ type: "schematic", key: "s1" });
    const h = await setupSettled({ deps: PlatformLink.createWebDeps(page) });
    await waitFor(() =>
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      ),
    );
    expect(h.connect).not.toHaveBeenCalled();
    await waitFor(() => expect(page.location.href).toBe(`${PAGE}?tab=2`));
  });

  it("should hold a page address link until a Core connects", async () => {
    const deps = PlatformLink.createWebDeps(createPage({ type: "range", key: "r1" }));
    const h = await setupSettled({ coreSelected: false, deps });
    await act(async () => {});
    expect(h.handlers.range).not.toHaveBeenCalled();
    act(() => {
      h.store.dispatch(Session.Core.select(CORE_KEY));
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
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
    await act(async () => {
      vi.advanceTimersByTime(Number(TimeSpan.seconds(31).milliseconds));
    });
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
    act(() => {
      h.store.dispatch(Session.Project.select(h.projectKey));
    });
    await waitFor(() =>
      expect(h.handlers.range).toHaveBeenCalledWith(
        expect.objectContaining({ key: "r1" }),
      ),
    );
  });

  it("should hold a link until a panel is selected", async () => {
    const h = await setupSettled({ panelSelected: false });
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL(["synnax://cluster/c1/schematic/s1"]);
    await waitFor(() => expect(h.connect).toHaveBeenCalledWith("c1"));
    await act(async () => {});
    expect(h.handlers.schematic).not.toHaveBeenCalled();
    const doc = await createPanel(h.projectKey);
    act(() => {
      h.store.dispatch(Session.Panel.select({ key: doc.key, windowKey: MAIN_WINDOW }));
    });
    await waitFor(() =>
      expect(h.handlers.schematic).toHaveBeenCalledWith(
        expect.objectContaining({ key: "s1" }),
      ),
    );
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
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    expect(live).toBe(true);
  });

  it("should hand the handler the active client, not the connect-time one", async () => {
    const h = await setupSettled();
    await waitFor(() => expect(h.settled()).toBe(true));
    h.openURL(["synnax://cluster/c1/range/r1"]);
    await waitFor(() => expect(h.handlers.range).toHaveBeenCalled());
    const received = h.handlers.range.mock.calls[0][0].client;
    expect(received).toBe(h.activeClient());
    expect(received).not.toBe(await h.connect.mock.results[0].value);
  });
});
