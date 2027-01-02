// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  combineReducers,
  type Dispatch,
  type Middleware,
  type Reducer,
  type Store as BaseStore,
  Tuple,
} from "@reduxjs/toolkit";
import { Drift, MAIN_WINDOW } from "@synnaxlabs/drift";
import {
  useDispatch as useReduxDispatch,
  useStore as useReduxStore,
} from "react-redux";

import { Account } from "@/session/account";
import { Analytics } from "@/session/analytics";
import { Channel } from "@/session/channel";
import { Color } from "@/session/color";
import { Core } from "@/session/core";
import { FileBrowser } from "@/session/file-browser";
import { Haul } from "@/session/haul";
import { ICD } from "@/session/icd";
import { Legacy } from "@/session/legacy";
import { LinePlot } from "@/session/lineplot";
import { Link } from "@/session/link";
import { Log } from "@/session/log";
import { Nav } from "@/session/nav";
import { Panel } from "@/session/panel";
import { Persist } from "@/session/persist";
import { Project } from "@/session/project";
import { Range } from "@/session/range";
import { Runtime } from "@/session/runtime";
import { Schematic } from "@/session/schematic";
import { Shortcut } from "@/session/shortcut";
import { Status } from "@/session/status";
import { Table } from "@/session/table";
import { Theme } from "@/session/theme";
import { Window } from "@/session/window";

// Only Synnax Desktop links an account, and only its app has a keychain.
const HAS_KEYCHAIN = Runtime.CORE_EMBEDDED && Runtime.ENGINE === "tauri";

const PERSIST_EXCLUDE: Array<Persist.ExcludeFn<State>> = [
  ...Core.PERSIST_EXCLUDE,
  ...LinePlot.PERSIST_EXCLUDE,
  ...Panel.PERSIST_EXCLUDE,
  ...Schematic.PERSIST_EXCLUDE,
  ...Table.PERSIST_EXCLUDE,
];

/**
 * Every slice lives in exactly one partition scope, under the schema its stored bytes
 * are parsed through, or in transient. Persist.open throws when one is missing from all
 * four. The console-state surface report reads it.
 *
 * @public
 */
export const PERSIST_SCOPES: Persist.Scopes<State> = {
  global: {
    [Account.SLICE_NAME]: Account.sliceStateZ,
    [Core.SLICE_NAME]: Core.sliceStateZ,
    [Channel.SLICE_NAME]: Channel.sliceStateZ,
    [Color.SLICE_NAME]: Color.sliceStateZ,
    [Theme.SLICE_NAME]: Theme.sliceStateZ,
    [Shortcut.SLICE_NAME]: Shortcut.sliceStateZ,
  },
  // Statuses, ranges, and the folders of racks belong to the cluster, not to a project
  // under it.
  core: {
    [FileBrowser.SLICE_NAME]: FileBrowser.sliceStateZ,
    [Project.SLICE_NAME]: Project.sliceStateZ,
    [Range.SLICE_NAME]: Range.sliceStateZ,
    [Status.SLICE_NAME]: Status.sliceStateZ,
  },
  project: { [Drift.SLICE_NAME]: Drift.sliceStateZ },
  // A window is a viewport, so its view of every document is stored under the window
  // rather than mixed into the project's.
  window: {
    [LinePlot.SLICE_NAME]: LinePlot.sliceStateZ,
    [Log.SLICE_NAME]: Log.sliceStateZ,
    [Nav.SLICE_NAME]: Nav.sliceStateZ,
    [Panel.SLICE_NAME]: Panel.sliceStateZ,
    [Schematic.SLICE_NAME]: Schematic.sliceStateZ,
    [Table.SLICE_NAME]: Table.sliceStateZ,
  },
  transient: [
    Analytics.SLICE_NAME,
    Haul.SLICE_NAME,
    ICD.SLICE_NAME,
    Link.SLICE_NAME,
    Persist.SLICE_NAME,
  ],
};

// Drift keys its windows by label; the key each label maps to is what the window-keyed
// slices store their state under. Main is always listed: its key recurs across
// launches, so its partition must outlive the close that ends a session.
const getWindows = (state: State): string[] => {
  const keys = Object.values(state[Drift.SLICE_NAME].labelKeys);
  return keys.includes(MAIN_WINDOW) ? keys : [MAIN_WINDOW, ...keys];
};

// A Core's state is partitioned by the cluster it connects to, not by the record the
// user picked: two records aimed at one cluster share a partition, and a Core that has
// never connected has no partition to open.
const getPersistContext = (state: State): Persist.Context => ({
  core: Core.selectClusterKey(state),
  project: state[Project.SLICE_NAME].selected,
});

export const ZERO_STATE: State = {
  [Account.SLICE_NAME]: Account.ZERO_SLICE_STATE,
  [Analytics.SLICE_NAME]: Analytics.ZERO_SLICE_STATE,
  [Core.SLICE_NAME]: Core.ZERO_SLICE_STATE,
  [Channel.SLICE_NAME]: Channel.ZERO_SLICE_STATE,
  [Color.SLICE_NAME]: Color.ZERO_SLICE_STATE,
  [Drift.SLICE_NAME]: Drift.ZERO_SLICE_STATE,
  [FileBrowser.SLICE_NAME]: FileBrowser.ZERO_SLICE_STATE,
  [Haul.SLICE_NAME]: Haul.ZERO_SLICE_STATE,
  [ICD.SLICE_NAME]: ICD.ZERO_SLICE_STATE,
  [Nav.SLICE_NAME]: Nav.ZERO_SLICE_STATE,
  [Panel.SLICE_NAME]: Panel.ZERO_SLICE_STATE,
  [Log.SLICE_NAME]: Log.ZERO_SLICE_STATE,
  [LinePlot.SLICE_NAME]: LinePlot.ZERO_SLICE_STATE,
  [Link.SLICE_NAME]: Link.ZERO_SLICE_STATE,
  [Persist.SLICE_NAME]: Persist.ZERO_SLICE_STATE,
  [Project.SLICE_NAME]: Project.ZERO_SLICE_STATE,
  [Range.SLICE_NAME]: Range.ZERO_SLICE_STATE,
  [Schematic.SLICE_NAME]: Schematic.ZERO_SLICE_STATE,
  [Status.SLICE_NAME]: Status.ZERO_SLICE_STATE,
  [Table.SLICE_NAME]: Table.ZERO_SLICE_STATE,
  [Theme.SLICE_NAME]: Theme.ZERO_SLICE_STATE,
  [Shortcut.SLICE_NAME]: Shortcut.ZERO_SLICE_STATE,
};

const combinedReducer = combineReducers({
  [Account.SLICE_NAME]: Account.reducer,
  [Analytics.SLICE_NAME]: Analytics.reducer,
  [Core.SLICE_NAME]: Core.reducer,
  [Channel.SLICE_NAME]: Channel.reducer,
  [Color.SLICE_NAME]: Color.reducer,
  [Drift.SLICE_NAME]: Drift.reducer,
  [FileBrowser.SLICE_NAME]: FileBrowser.reducer,
  [Haul.SLICE_NAME]: Haul.reducer,
  [ICD.SLICE_NAME]: ICD.reducer,
  [Nav.SLICE_NAME]: Nav.reducer,
  [Panel.SLICE_NAME]: Panel.reducer,
  [Log.SLICE_NAME]: Log.reducer,
  [LinePlot.SLICE_NAME]: LinePlot.reducer,
  [Link.SLICE_NAME]: Link.reducer,
  [Persist.SLICE_NAME]: Persist.reducer,
  [Project.SLICE_NAME]: Project.reducer,
  [Range.SLICE_NAME]: Range.reducer,
  [Schematic.SLICE_NAME]: Schematic.reducer,
  [Status.SLICE_NAME]: Status.reducer,
  [Table.SLICE_NAME]: Table.reducer,
  [Theme.SLICE_NAME]: Theme.reducer,
  [Shortcut.SLICE_NAME]: Shortcut.reducer,
}) as unknown as Reducer<State, Action>;

// hydrate replaces the swapped slices wholesale on a session context switch. Drift
// merges instead, keeping the windows this process is actually running.
export const reducer: Reducer<State, Action> = (state, action) => {
  if (state != null && Persist.matchHydrate<State>(action)) {
    const { payload } = action;
    const stored = payload[Drift.SLICE_NAME];
    const live = state[Drift.SLICE_NAME];
    state = { ...state, ...payload };
    if (stored != null) state[Drift.SLICE_NAME] = Drift.restoreWindows(live, stored);
  }
  return combinedReducer(state, action);
};

export interface State {
  [Account.SLICE_NAME]: Account.SliceState;
  [Analytics.SLICE_NAME]: Analytics.SliceState;
  [Core.SLICE_NAME]: Core.SliceState;
  [Channel.SLICE_NAME]: Channel.SliceState;
  [Color.SLICE_NAME]: Color.SliceState;
  [Drift.SLICE_NAME]: Drift.SliceState;
  [FileBrowser.SLICE_NAME]: FileBrowser.SliceState;
  [Haul.SLICE_NAME]: Haul.SliceState;
  [ICD.SLICE_NAME]: ICD.SliceState;
  [Log.SLICE_NAME]: Log.SliceState;
  [LinePlot.SLICE_NAME]: LinePlot.SliceState;
  [Link.SLICE_NAME]: Link.SliceState;
  [Persist.SLICE_NAME]: Persist.SliceState;
  [Project.SLICE_NAME]: Project.SliceState;
  [Nav.SLICE_NAME]: Nav.SliceState;
  [Panel.SLICE_NAME]: Panel.SliceState;
  [Range.SLICE_NAME]: Range.SliceState;
  [Schematic.SLICE_NAME]: Schematic.SliceState;
  [Status.SLICE_NAME]: Status.SliceState;
  [Table.SLICE_NAME]: Table.SliceState;
  [Theme.SLICE_NAME]: Theme.SliceState;
  [Shortcut.SLICE_NAME]: Shortcut.SliceState;
}

export type Action =
  | Account.Action
  | Analytics.Action
  | Core.Action
  | Channel.Action
  | Color.Action
  | Drift.Action
  | FileBrowser.Action
  | Haul.Action
  | ICD.Action
  | Log.Action
  | LinePlot.Action
  | Link.Action
  | Nav.Action
  | Panel.Action
  | Project.Action
  | Range.Action
  | Schematic.Action
  | Status.Action
  | Table.Action
  | Theme.Action
  | Shortcut.Action
  | Persist.Action;

export type Store = BaseStore<State, Action>;

const DEFAULT_WINDOW_PROPS: Omit<Drift.WindowProps, "key"> = {
  visible: IS_DEV,
  size: { width: 800, height: 600 },
  minSize: { width: 625, height: 375 },
};

const BASE_MIDDLEWARE = [
  Window.removalMiddleware,
  ...Core.MIDDLEWARE,
  ...ICD.MIDDLEWARE,
  ...LinePlot.MIDDLEWARE,
  ...Log.MIDDLEWARE,
  ...Nav.MIDDLEWARE,
  ...Panel.MIDDLEWARE,
  ...Schematic.MIDDLEWARE,
  ...Table.MIDDLEWARE,
];

export interface CreateStoreOptions extends Partial<
  Pick<
    Drift.ConfigureStoreOptions<State, Action>,
    "enablePrerender" | "debug" | "runtime" | "preloadedState"
  >
> {
  enablePersistence?: boolean;
  /** Overrides the persistence KV store. Tests inject an in-memory KV. */
  openKV?: Persist.KVOpener;
  /**
   * Receives each storage failure persistence recovers from. Defaults to console.error.
   */
  onPersistError?: (error: Error) => void;
  /** An invite code the page's address brought, which the login surface fills in. */
  invite?: Link.Invite | null;
}

export const createStore = async (opts: CreateStoreOptions = {}): Promise<Store> => {
  const {
    runtime = Runtime.createDrift<State, Action>(),
    enablePrerender = !IS_DEV,
    debug = false,
    enablePersistence = true,
    openKV,
    onPersistError,
    invite,
  } = opts;
  let { preloadedState } = opts;
  const middleware: Middleware[] = [...BASE_MIDDLEWARE];
  if (enablePersistence) {
    const persist = await Persist.open<State>({
      initial: ZERO_STATE,
      scopes: PERSIST_SCOPES,
      getContext: getPersistContext,
      getWindows,
      lens: Window.LENS,
      exclude: PERSIST_EXCLUDE,
      vault: HAS_KEYCHAIN ? Account.createVault() : undefined,
      migrate: Legacy.migrate,
      openKV,
      onError: onPersistError,
    });
    preloadedState ??= persist.initialState;
    middleware.push(persist.middleware);
    // On each start, not only in the migration: an install that upgraded before this
    // release still holds them, and a rollback saves them again.
    if (Runtime.isMainWindow())
      Legacy.clearPasswords().catch((err: unknown) =>
        (onPersistError ?? console.error)(
          new Error("failed to clear the passwords an old release saved", {
            cause: err,
          }),
        ),
      );
  }
  const store = await Drift.configureStore<State, Action>({
    runtime,
    preloadedState,
    // The checks run only in dev, where their timing warnings only track machine load.
    middleware: (def) =>
      new Tuple(
        ...def({
          immutableCheck: { warnAfter: Infinity },
          serializableCheck: { warnAfter: Infinity },
        }),
        ...middleware,
      ),
    reducer,
    enablePrerender,
    debug,
    defaultWindowProps: DEFAULT_WINDOW_PROPS,
  });
  if (invite != null) store.dispatch(Link.receiveInvite(invite));
  return store;
};

export const useStore = useReduxStore.withTypes<Store>();
export const useDispatch = useReduxDispatch.withTypes<Dispatch<Action>>();
