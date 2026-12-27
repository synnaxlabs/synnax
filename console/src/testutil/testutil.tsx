// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { EnhancedStore } from "@reduxjs/toolkit";
import {
  type access,
  type connection,
  panel,
  type project,
  type resource,
  type Synnax as Client,
  type SynnaxParams,
} from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Access, Code, Synnax } from "@synnaxlabs/pluto";
import { type aether, eraser, telem } from "@synnaxlabs/pluto/ether";
import { deep, id, type runtime, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import {
  act,
  render,
  renderHook,
  type RenderHookOptions,
  type RenderHookResult,
  type RenderOptions,
  type RenderResult,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  type CSSProperties,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
} from "react";
import { Provider } from "react-redux";
import { assert, onTestFinished } from "vitest";

import { FileBrowser } from "@/platform/file-browser";
import { Portal } from "@/platform/portal";
import { createTestPortal } from "@/platform/portal/testutil";
import { Session } from "@/session";
import {
  createAsyncSynnaxWrapper,
  createSynnaxWrapper,
  disableActEnvironment,
} from "@/testutil/Synnax";

/** Generates a unique search term that the Core search keeps as one word. */
export const uniqueToken = (): string =>
  `tok${id.create().replace(/[^a-zA-Z0-9]/g, "")}`;

/**
 * Creates a UUID whose last six bytes repeat the given hex nibble. Gorp lists
 * UUID-keyed records ordered by the trailing bytes of the key, so a key ending in zeros
 * sorts first and one ending in f sorts last.
 */
export const createKeyEndingIn = (nibble: string): string =>
  `${uuid.create().slice(0, 24)}${nibble.repeat(12)}`;

/**
 * Waits for and returns the trigger button of the (single) mounted Pluto dialog-based
 * select, which renders no accessible role or stable text.
 */
export const findDialogTrigger = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const el = document.querySelector<HTMLElement>(".lyra-dialog__trigger");
    assertDefined(el, "dialog trigger not found");
    return el;
  });

/** Finds the close button of the rendered Pluto tag whose text matches name. */
export const findTagCloseButton = (name: string): HTMLElement => {
  const btn = screen
    .getByText(name)
    .closest(".lyra-tag")
    ?.querySelector<HTMLElement>(".lyra-tag__close");
  assertDefined(btn, `close button for tag ${name} not found`);
  return btn;
};

/**
 * Polls the store until the active window has a focused tab (the definite session
 * effect of opening a tab via Panel.useOpenTab) and returns its key.
 */
export const waitForFocusedTab = async (store: TestStore): Promise<string> =>
  await waitFor(() => {
    const state = store.getState();
    const panelKey = Session.Panel.selectSelected(state);
    const focused =
      panelKey == null
        ? undefined
        : Session.Panel.selectSelectedTabs(state, panelKey)[0];
    assertDefined(focused, "no tab focused");
    return focused;
  });

/**
 * Polls until the active window's focused tab resolves to a tab in the selected panel's
 * document and returns it. Bridges the session focus state (a tab key) and the panel
 * document (fetched from the Core) that together define what a Panel.useOpenTab call
 * produced.
 */
export const resolveFocusedTab = async (
  store: TestStore,
  client: Client,
  match?: (tab: panel.Tab) => boolean,
): Promise<panel.Tab> =>
  await waitFor(async () => {
    const state = store.getState();
    const panelKey = Session.Panel.selectSelected(state);
    const focused =
      panelKey == null
        ? undefined
        : Session.Panel.selectSelectedTabs(state, panelKey)[0];
    assertDefined(focused, "no tab focused");
    assertDefined(panelKey, "no panel selected");
    const doc = await client.panels.retrieve(panelKey);
    const tab = panel.findTab(doc.root, focused);
    assertDefined(tab, "focused tab not found in panel");
    // Placement lands focus one dispatch after the click, so a test opening a
    // second tab must poll until focus reaches the expected one rather than
    // reading the still-focused prior tab.
    assert(match == null || match(tab), "focused tab does not match");
    return tab;
  });

/**
 * Polls until a resource of another project waits for that project to open, and returns
 * it. A spec that mounts no Panel.useOpenPending leaves it waiting.
 */
export const resolvePendingOpen = async (
  store: TestStore,
): Promise<Session.Link.Pending> =>
  await waitFor(() => {
    const { pending } = store.getState()[Session.Link.SLICE_NAME];
    assertDefined(pending, "no resource waits on a project");
    return pending;
  });

/**
 * Creates a project on the Core and marks it active in the session. Panel placement
 * (Panel.useOpenTab) auto-creates panels under the active project, so any spec that
 * exercises opening a tab must establish one first.
 */
export const selectTestProject = async (
  store: TestStore,
  client: Client,
): Promise<string> => {
  const proj = await client.projects.create({ name: id.create() });
  store.dispatch(Session.Project.select(proj.key));
  return proj.key;
};

export interface CaptureStatusesProps {
  onStatuses: (statuses: Status.NotificationSpec[]) => void;
}

// Longer than any spec runs, so a status never drops off while a spec reads it.
const CAPTURE_EXPIRATION = TimeSpan.hours(1);

/**
 * Reports the status notifications to onStatuses on every change. Mount alongside the
 * UI under test to observe statuses raised during a component render. Unlike a toast,
 * a captured status stays until it is silenced. The report lands in the commit that
 * changed them, so it is current once a `findBy*` query sees that commit.
 */
export const CaptureStatuses = ({ onStatuses }: CaptureStatusesProps): null => {
  const { statuses } = Status.useNotifications({ expiration: CAPTURE_EXPIRATION });
  useLayoutEffect(() => {
    onStatuses(statuses);
  }, [onStatuses, statuses]);
  return null;
};

/** The haul provider the app mounts through `Pluto.Context`, kept in the session. */
export const HaulProvider = ({ children }: PropsWithChildren): ReactElement => (
  <Haul.Provider {...Session.Haul.useProviderProps()}>{children}</Haul.Provider>
);

export type ConsolePreloadedState = Partial<Session.State>;

// withSelectedProject seeds the selected project for surfaces that production mounts
// inside Project.Guard.
export const withSelectedProject = (
  key: project.Key,
  state: ConsolePreloadedState = {},
): ConsolePreloadedState => ({
  ...state,
  [Session.Project.SLICE_NAME]: {
    ...Session.Project.ZERO_SLICE_STATE,
    selected: key,
  },
});

export interface ConsoleTestProviderOptions {
  preloadedState?: ConsolePreloadedState;
  /** Label of the window the store believes it runs in; defaults to main. */
  windowLabel?: string;
}

/**
 * Builds the Console test store with the app's createStore, but with a NoopRuntime in
 * place of the Tauri runtime and no persistence. Window actions (Drift.focusWindow,
 * createWindow) resolve their labels exactly as they do in production. This is the one
 * Console store — every render helper below is backed by it.
 */
export const createTestStore = async (options: ConsoleTestProviderOptions = {}) => {
  const { preloadedState, windowLabel } = options;
  return await Session.createStore({
    runtime: new Drift.NoopRuntime(windowLabel),
    preloadedState: deep.copy({ ...Session.ZERO_STATE, ...preloadedState }),
    enablePersistence: false,
    enablePrerender: false,
  });
};

export type TestStore = Awaited<ReturnType<typeof createTestStore>>;

/** @returns the range the session added under key, or undefined. */
export const selectRange = (
  state: Session.Range.StoreState,
  key: string,
): Session.Range.State | undefined =>
  state[Session.Range.SLICE_NAME].ranges.find((r) => r.key === key);

const ADDITIONAL_REGISTRY = eraser.REGISTRY;

// A browser lays the specs out, so they get a box the size of a window. A form or list
// in a box of no height draws nothing.
const WINDOW_STYLE: CSSProperties = {
  display: "flex",
  flexDirection: "column",
  width: 1280,
  height: 800,
};

const NO_BINDINGS: Record<string, string[]> = {};

/** The platform of every spec's Shortcut.Provider, so Mod is Ctrl wherever it runs. */
export const SHORTCUT_OS: runtime.OS = "Linux";

const composeConsole = (
  SynnaxWrapper: FC<PropsWithChildren>,
  store: EnhancedStore,
  portal: Portal.Client = createTestPortal().client,
  bindings: Record<string, string[]> = NO_BINDINGS,
  os: runtime.OS = SHORTCUT_OS,
): FC<PropsWithChildren> => {
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <SynnaxWrapper>
      <Portal.Provider client={portal}>
        <Theming.Provider theme={Theming.SYNNAX_LIGHT}>
          {/* No languages: a grammar starts Monaco's background tokenizer, which throws
              when a spec unmounts its editor before the first tokens arrive. */}
          <Code.Provider>
            <FileBrowser.Provider>
              <Shortcut.Provider bindings={bindings} os={os}>
                <Provider store={store}>
                  <Session.Modals.Context>
                    <div style={WINDOW_STYLE}>{children}</div>
                  </Session.Modals.Context>
                </Provider>
              </Shortcut.Provider>
            </FileBrowser.Provider>
          </Code.Provider>
        </Theming.Provider>
      </Portal.Provider>
    </SynnaxWrapper>
  );
  return Wrapper;
};

/**
 * Renders a tree that suspends on a cold cache, resolving once its render commits.
 * RTL's own `render` never commits a tree that suspends during the initial render,
 * leaving the container empty.
 */
export const renderSuspended = async (
  ui: ReactElement,
  options?: RenderOptions,
): Promise<RenderResult> => {
  let rendered!: RenderResult;
  await act(async () => {
    rendered = render(ui, options);
  });
  return rendered;
};

export interface RenderWithConsoleOptions extends RenderOptions {
  preloadedState?: ConsolePreloadedState;
  store?: TestStore;
  /** Defaults to a portal that cannot be reached. */
  portal?: Portal.Client;
}

export const renderWithConsole = async (
  ui: ReactElement,
  options: RenderWithConsoleOptions = {},
): Promise<RenderResult & { store: TestStore }> => {
  const { preloadedState, store, portal, ...rest } = options;
  const resolvedStore = store ?? (await createTestStore({ preloadedState }));
  const Wrapper = composeConsole(
    createSynnaxWrapper({ client: null, additionalRegistry: ADDITIONAL_REGISTRY }),
    resolvedStore,
    portal,
  );
  return {
    ...(await renderSuspended(ui, { wrapper: Wrapper, ...rest })),
    store: resolvedStore,
  };
};

export interface RenderLinkHookOptions {
  client?: Client | null;
  preloadedState?: ConsolePreloadedState;
  /** Defaults to a portal that cannot be reached. */
  portal?: Portal.Client;
}

export const renderLinkHook = async <H,>(
  useHook: () => H,
  options: RenderLinkHookOptions = {},
): Promise<{ handler: H; store: TestStore; modals: Session.Modals.Store }> => {
  const { client = null, preloadedState, portal } = options;
  const store = await createTestStore({ preloadedState });
  const Wrapper = composeConsole(
    createSynnaxWrapper({ client, additionalRegistry: ADDITIONAL_REGISTRY }),
    store,
    portal,
  );
  const useHandle = () => ({
    handler: useHook(),
    modals: Session.Modals.useStore("renderLinkHook"),
  });
  const { result } = renderHook(useHandle, { wrapper: Wrapper });
  return { handler: result.current.handler, store, modals: result.current.modals };
};

/**
 * Runs the handler of useLink for the key, and renders the modal it opens in a dialog.
 * @throws if the handler does not open exactly one modal.
 */
export const renderLinkedModal = async (
  useLink: () => (params: { client: Client; key: string }) => Promise<void>,
  client: Client,
  key: string,
): Promise<void> => {
  const { handler, modals } = await renderLinkHook(useLink);
  await handler({ client, key });
  assert.lengthOf(modals.getState(), 1);
  const [entry] = modals.getState();
  const { wrapper } = await createConsoleWrapper({ client });
  await act(async () => {
    render(
      <Dialog.Frame variant="modal" visible>
        {entry.render()}
      </Dialog.Frame>,
      { wrapper },
    );
  });
};

export interface RenderHookWithConsoleOptions<Props> extends RenderHookOptions<Props> {
  preloadedState?: ConsolePreloadedState;
  store?: TestStore;
  client?: Client | null;
  /** Defaults to a portal that cannot be reached. */
  portal?: Portal.Client;
}

export const renderHookWithConsole = async <Result, Props>(
  cb: (props: Props) => Result,
  options: RenderHookWithConsoleOptions<Props> = {},
): Promise<RenderHookResult<Result, Props> & { store: TestStore }> => {
  const { preloadedState, store, client = null, portal, ...rest } = options;
  const resolvedStore = store ?? (await createTestStore({ preloadedState }));
  const Wrapper = composeConsole(
    createSynnaxWrapper({ client, additionalRegistry: ADDITIONAL_REGISTRY }),
    resolvedStore,
    portal,
  );
  return { ...renderHook(cb, { wrapper: Wrapper, ...rest }), store: resolvedStore };
};

const createRemoteFactory = (client: Client): telem.Factory => {
  const feed = client.openFeed();
  onTestFinished(async () => await feed.close());
  const { channels } = client;
  return new telem.RemoteFactory({
    feed,
    channels,
    timesWithData: async (tr, key) => await client.timesWithData(tr, key),
    now: () => TimeStamp.now(),
  });
};

export interface CreateConsoleWrapperParams {
  client: Client | null;
  preloadedState?: ConsolePreloadedState;
  store?: TestStore;
  /** Extra Aether components merged over the default (eraser) test registry. */
  additionalRegistry?: aether.ComponentRegistry;
  /**
   * Serves the samples of the client's channels to components that draw them. Call it
   * inside a test: the feed closes when that test finishes.
   */
  telemetry?: boolean;
  /** Defaults to a portal that cannot be reached. */
  portal?: Portal.Client;
  /** The connection status that the Synnax context reports. Defaults to disconnected. */
  connectionStatus?: connection.Status;
  /** Leaves the permissions unloaded, for a spec of a failed permissions load. */
  skipPermissionLoad?: boolean;
  /** The keys of each command. Defaults to none. */
  bindings?: Record<string, string[]>;
  /** The platform of the Shortcut.Provider. Defaults to {@link SHORTCUT_OS}. */
  os?: runtime.OS;
}

export const createConsoleWrapper = async ({
  client,
  preloadedState,
  store,
  additionalRegistry,
  telemetry = false,
  portal,
  connectionStatus,
  skipPermissionLoad = false,
  bindings,
  os,
}: CreateConsoleWrapperParams): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  const resolvedStore = store ?? (await createTestStore({ preloadedState }));
  // The Console renders nothing before the permissions load, so no item that a
  // permission gates mounts after the first render.
  if (client != null && !skipPermissionLoad) {
    const { role } = await client.users.current.retrieve();
    await client.access.policies.watch({ roles: [role] }).retrieve();
  }
  const SynnaxWrapper = await createAsyncSynnaxWrapper({
    client,
    connectionStatus,
    additionalRegistry: { ...ADDITIONAL_REGISTRY, ...additionalRegistry },
    telemFactories:
      client != null && telemetry ? [createRemoteFactory(client)] : undefined,
  });
  return {
    wrapper: composeConsole(SynnaxWrapper, resolvedStore, portal, bindings, os),
    store: resolvedStore,
  };
};

/**
 * Warms the client's permission cache with a resolved grant for `action` on `id`, so
 * synchronous Access checks (createGranted, updateGranted) used by file importers pass
 * exactly as they do in a running app.
 */
export const awaitGranted = async (
  client: Client,
  id: resource.ID,
  action: access.Action = "create",
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  const useGrant = () => Access.useGranted({ objects: id, action });
  const { result } = renderHook(useGrant, { wrapper });
  await waitFor(() => {
    if (!result.current) throw new Error(`${action} grant did not resolve`);
  });
};

export interface CreateConnectedConsoleWrapperParams extends CreateConsoleWrapperParams {
  /** Connection parameters handed to the production Pluto Synnax.Provider. */
  connParams: SynnaxParams;
}

/**
 * Like createConsoleWrapper, but nests the production Pluto Synnax.Provider inside the
 * stack, so Synnax.useConnectionStatus reflects a live connection to the Core at
 * connParams, the same wiring the app uses in production.
 */
export const createConnectedConsoleWrapper = async ({
  connParams,
  ...args
}: CreateConnectedConsoleWrapperParams): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  disableActEnvironment();
  const { wrapper: Console, store } = await createConsoleWrapper(args);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
    </Console>
  );
  return { wrapper: Wrapper, store };
};

export interface CreateStatusConsoleWrapperParams extends CreateConsoleWrapperParams {
  /** Connection status the Synnax context reports. */
  status?: connection.Status;
}

/**
 * Like createConsoleWrapper, but the Synnax context reports the given client and status
 * without connecting the client, the way the Console sees a Core that refuses the
 * connection.
 */
export const createStatusConsoleWrapper = async ({
  client,
  status,
  ...args
}: CreateStatusConsoleWrapperParams): Promise<{
  wrapper: FC<PropsWithChildren>;
  store: TestStore;
}> => {
  if (client != null) disableActEnvironment();
  const { wrapper: Console, store } = await createConsoleWrapper({
    ...args,
    client: null,
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Synnax.TestProvider client={client} status={status}>
        {children}
      </Synnax.TestProvider>
    </Console>
  );
  Wrapper.displayName = "StatusConsoleWrapper";
  return { wrapper: Wrapper, store };
};

export interface StatusHarness {
  store: TestStore;
  /** Changes the connection status the Synnax context reports. */
  setStatus: (status?: connection.Status) => void;
  /** Changes the client the Synnax context reports, as a change of the Core does. */
  setClient: (client: Client | null) => void;
}

/**
 * Renders the UI the way {@link createStatusConsoleWrapper} wraps it, and lets the spec
 * change the status and the client afterwards.
 */
export const renderWithStatus = async (
  ui: ReactElement,
  { client, status, ...args }: CreateStatusConsoleWrapperParams,
): Promise<StatusHarness> => {
  if (client != null) disableActEnvironment();
  const { wrapper, store } = await createConsoleWrapper({ ...args, client: null });
  const current = { client, status };
  const wrap = (): ReactElement => (
    <Synnax.TestProvider {...current}>{ui}</Synnax.TestProvider>
  );
  const { rerender } = render(wrap(), { wrapper });
  return {
    store,
    setStatus: (next) => {
      current.status = next;
      rerender(wrap());
    },
    setClient: (next) => {
      current.client = next;
      rerender(wrap());
    },
  };
};

const SessionSynnaxProvider = ({ children }: PropsWithChildren): ReactElement => {
  const core = Session.Core.useSelectSelected();
  // The provider compares params by value, so the cached cluster key, user, and last
  // token save must not count.
  let connParams: SynnaxParams | undefined;
  if (core != null) {
    const { clusterKey: _, user: __, lastTokenSave: ___, ...params } = core;
    connParams = params;
  }
  return <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>;
};
SessionSynnaxProvider.displayName = "SessionSynnaxProvider";

/**
 * Like createConnectedConsoleWrapper, but derives the provider's connection params from
 * the store's selected Core and logs in with its credentials. Use for tests that
 * exercise the login -> select -> connect flow.
 */
export const createSessionConsoleWrapper = async (
  args: CreateConsoleWrapperParams,
): Promise<{ wrapper: FC<PropsWithChildren>; store: TestStore }> => {
  disableActEnvironment();
  const { wrapper: Console, store } = await createConsoleWrapper(args);
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <SessionSynnaxProvider>{children}</SessionSynnaxProvider>
    </Console>
  );
  Wrapper.displayName = "SessionConsoleWrapper";
  return { wrapper: Wrapper, store };
};

/**
 * Creates a wrapper that provides only the Redux store, for slice and selector specs.
 */
export const createStoreWrapper = (store: EnhancedStore): FC<PropsWithChildren> => {
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Provider store={store}>{children}</Provider>
  );
  Wrapper.displayName = "StoreWrapper";
  return Wrapper;
};
