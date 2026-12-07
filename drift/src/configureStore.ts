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
import { deep, errors } from "@synnaxlabs/x";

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
  ZERO_SLICE_STATE,
} from "@/state";
import { sugar } from "@/sugar";
import { syncInitial } from "@/sync";
import { validateAction } from "@/validate";
import { MAIN_WINDOW, resetTransientState, type WindowProps } from "@/window";

export type Enhancers = readonly StoreEnhancer[];

/**
 * Extends the default configureStore options to add a runtime argument.
 * See configureStore for more details.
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

/*
 * The internal function. We export with a strict type annotation so TS doesn't complain
 */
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
  // This needs to remain as a `let` definition, because we need to be able to return
  // the dynamically assigned store instance within the receivePreloadedStateAndListen.
  let store: EnhancedStore<S, A | Action> | undefined;
  // eslint-disable-next-line prefer-const
  store = base<S, A, M, E>({
    ...opts,
    preloadedState: deep.freeze(
      await receivePreloadedStateAndListen(
        debug,
        runtime,
        () => store,
        defaultWindowProps,
        preloadedState,
      ),
    ),
    middleware: configureMiddleware(middleware, runtime, debug),
  });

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
    if (typeof preloadedState === "function")
      return resetInitialState<S>(defaultWindowProps, debug, await preloadedState());
    return resetInitialState<S>(defaultWindowProps, debug, preloadedState);
  }

  // If we're in a non-main window, we need to request the initial state from the main
  // window. We need to create a new promise to resolve the initial state because
  // there's a two promise process happening here.
  //
  // Promise 1: (statePromise) This promise will be resolved when the main window
  // sends the initial state to this window. This is the condition we're ultimate
  // waiting on.
  // Promise 2: (startListening) This coroutine will call subscribe and **then**
  // emit a message to the main window requesting the initial state. This coroutine
  // maintains the subscribe then emit order, so we don't accidentally miss the
  // initial state message from the main window.
  const statePromise = await new Promise<S | undefined>((resolve, reject) => {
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
    // We're safe to void here because we're catching and rejecting the error in
    // the state promise.
    void startListening();
  });
  return statePromise;
};

/**
 * configureStore replaces the standard Redux Toolkit configureStore function with one
 * that enables Drift to synchronize state between windows. The API is identical to the
 * standard configureStore function, except for two important differences.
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
 * @returns A !PROMISE! that resolves to a Redux store. This is necessary because the
 * store must receive it's initial state from the main window, which is an asynchronous
 * operation. The promise will resolve when the store is configured and the window is
 * ready for use.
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
    drift.windows[MAIN_WINDOW] = ZERO_SLICE_STATE.windows[MAIN_WINDOW];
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
