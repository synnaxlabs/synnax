// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Action as BaseAction,
  configureStore as base,
  type ConfigureStoreOptions as BaseOpts,
  type EnhancedStore,
  type StoreEnhancer,
  type Tuple,
  type UnknownAction,
} from "@reduxjs/toolkit";
import { errors } from "@synnaxlabs/x";

import { configureMiddleware, type Middlewares } from "@/middleware";
import type { Runtime } from "@/runtime";
import {
  type Action,
  closeWindow,
  ensureOrdinals,
  internalSetInitial,
  setWindowStage,
  SLICE_NAME,
  type StoreState,
} from "@/state";
import { sugar } from "@/sugar";
import { syncInitial } from "@/sync";
import { validateAction } from "@/validate";
import {
  INITIAL_MAIN_WINDOW_STATE,
  MAIN_WINDOW,
  resetTransientState,
  type WindowProps,
} from "@/window";

export type Enhancers = readonly StoreEnhancer[];

/**
 * Extends the default configureStore options to add a runtime argument.
 */
export interface ConfigureStoreOptions<
  S extends StoreState,
  A extends BaseAction = UnknownAction,
  M extends Tuple<Middlewares<S>> = Tuple<Middlewares<S>>,
  E extends Tuple<Enhancers> = Tuple<Enhancers>,
> extends Omit<BaseOpts<S, A, M, E>, "preloadedState"> {
  runtime: Runtime<S, A | Action>;
  debug?: boolean;
  preloadedState?: S | (() => Promise<S | undefined>);
  enablePrerender?: boolean;
  defaultWindowProps?: Omit<WindowProps, "key">;
}

// configureStore exports this function with an explicit type, so that TS accepts it.
const configureStoreInternal = async <
  S extends StoreState,
  A extends BaseAction = UnknownAction,
  M extends Tuple<Middlewares<S>> = Tuple<Middlewares<S>>,
  E extends Tuple<Enhancers> = Tuple<Enhancers>,
>({
  runtime,
  preloadedState,
  middleware,
  debug = false,
  enablePrerender = true,
  defaultWindowProps,
  ...opts
}: ConfigureStoreOptions<S, A, M, E>): Promise<EnhancedStore<S, A | Action>> => {
  await runtime.configure();
  // A let, because receivePreloadedStateAndListen reads the store through getStore.
  let store: EnhancedStore<S, A | Action> | undefined;
  // eslint-disable-next-line prefer-const
  store = base<S, A, M, E>({
    ...opts,
    preloadedState: await receivePreloadedStateAndListen(
      debug,
      runtime,
      () => store,
      defaultWindowProps,
      preloadedState,
    ),
    middleware: configureMiddleware(middleware, runtime, debug),
  });

  // A window whose page failed before it made a store cannot report its own close.
  if (runtime.isMain())
    await runtime.onWindowDestroyed((label) =>
      store?.dispatch(closeWindow({ key: label })),
    );
  await syncInitial(store.getState().drift, store.dispatch, runtime, debug);
  const label = runtime.label();
  store.dispatch(
    internalSetInitial({ enablePrerender, defaultWindowProps, debug, label }),
  );
  store.dispatch(setWindowStage({ stage: "created" }));
  runtime.onCloseRequested(() => store?.dispatch(closeWindow({})));
  return store;
};

const receivePreloadedStateAndListen = async <
  S extends StoreState,
  A extends BaseAction = UnknownAction,
>(
  debug: boolean,
  runtime: Runtime<S, A>,
  getStore: () => EnhancedStore<S, A | Action> | undefined,
  defaultWindowProps: Omit<WindowProps, "key"> | undefined,
  preloadedState: (() => Promise<S | undefined>) | S | undefined,
): Promise<S | undefined> => {
  if (runtime.isMain()) {
    await runtime.subscribe(({ action, emitter, sendState }) => {
      const store = getStore();
      if (store == null) return;
      if (action != null) {
        validateAction(action);
        store.dispatch(sugar(action, emitter));
        return;
      }
      const state = store.getState();
      if (sendState === true)
        runtime
          .emit({ state }, emitter)
          .catch((err: unknown) =>
            console.error(`failed to send state to ${emitter}`, err),
          );
    });
    const state =
      typeof preloadedState === "function" ? await preloadedState() : preloadedState;
    return resetInitialState<S>(defaultWindowProps, debug, state);
  }

  // A non-main window asks the main window for its state. It subscribes before it asks,
  // so the reply cannot arrive before the listener.
  return await new Promise<S | undefined>((resolve, reject) => {
    const startListening = async () => {
      try {
        await runtime.subscribe(({ action, emitter, state }) => {
          const s = getStore();
          if (s == null) {
            if (state != null) return resolve(state);
            return;
          }
          if (action == null) return;
          validateAction(action);
          s.dispatch(sugar(action, emitter));
        });
        await runtime.emit({ sendState: true }, MAIN_WINDOW);
      } catch (e) {
        reject(errors.fromUnknown(e));
      }
    };
    void startListening();
  });
};

/**
 * configureStore replaces the standard Redux Toolkit configureStore function with one
 * that enables Drift to synchronize state between windows. It takes a runtime, and it
 * returns a promise of the store.
 * @param options.runtime - The main runtime of the application. This should be chosen
 * based on the platform you are running on (Tauri, etc.).
 * @param options.debug - If true, Drift will log debug information to the console.
 * @default false
 * @param options.enablePrerender - If true, Drift will create an invisible,
 * pre-rendered window before it is needed. While it adds an additional process to your
 * application, it also dramatically reduces the time it takes to open a new window.
 * @default true
 * @param options.defaultWindowProps - A partial set of window props to merge with the
 * props passed to drift.createWindow. This is useful for setting default window
 * properties, especially with prerendering. @default {}
 * @returns a promise that resolves to a Redux store once the store receives its initial
 * state from the main window and the window is ready for use.
 */
export const configureStore: <
  S extends StoreState,
  A extends BaseAction = UnknownAction,
  M extends Tuple<Middlewares<S>> = Tuple<Middlewares<S>>,
  E extends Tuple<Enhancers> = Tuple<Enhancers>,
>(
  options: ConfigureStoreOptions<S, A, M, E>,
) => Promise<EnhancedStore<S, A | Action>> = configureStoreInternal;

const resetInitialState = <S extends StoreState>(
  defaultWindowProps?: Omit<WindowProps, "key">,
  debug?: boolean,
  state?: S,
): S | undefined => {
  if (state == null) return state;
  const drift = state[SLICE_NAME];
  drift.config.debug = debug ?? drift.config.debug;
  // A close of the main window can persist the slice without it. The main window runs
  // whenever this does, and nothing shows a window missing from the slice.
  if (!(MAIN_WINDOW in drift.windows)) {
    drift.windows[MAIN_WINDOW] = INITIAL_MAIN_WINDOW_STATE;
    drift.labelKeys[MAIN_WINDOW] = MAIN_WINDOW;
    drift.keyLabels[MAIN_WINDOW] = MAIN_WINDOW;
  }
  drift.windows = Object.fromEntries(
    Object.entries(drift.windows)
      .filter(([, window]) => window.reserved)
      .map(([key, window]) => {
        const next = resetTransientState(window);
        if (defaultWindowProps?.visible != null)
          next.visible = defaultWindowProps.visible;
        return [key, next];
      }),
  );
  ensureOrdinals(drift);
  return state;
};
