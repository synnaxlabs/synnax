// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  render as rtlRender,
  renderHook as rtlRenderHook,
  type RenderHookOptions as RTLRenderHookOptions,
  type RenderHookResult as RTLRenderHookResult,
  type RenderOptions as RTLRenderOptions,
  type RenderResult as RTLRenderResult,
  waitFor,
  within,
} from "@testing-library/react";
import {
  type FC,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  type RefObject,
  useEffect,
} from "react";
import { expect } from "vitest";

import { Aether } from "@/aether";
import type { aether } from "@/aether/aether";
import { Errors } from "@/errors";
import {
  buildStack,
  type MountedProviders,
  type ProviderOptions,
} from "@/testutil/providers";
import { Canvas } from "@/vis/canvas";
import type { canvasTest } from "@/vis/render/testutil";

/** Options for {@link render}: provider toggles plus standard RTL render options
 * (minus `wrapper`, which the harness owns). */
export interface RenderOptions extends ProviderOptions {
  rtl?: Omit<RTLRenderOptions, "wrapper">;
}

interface Mounted {
  /** Root of the worker tree. Use `root.findChildAtPath(...)` to grab any mounted
   * component by path. */
  root: aether.Root;
  /** Provider instances mounted on the worker, by name. */
  providers: MountedProviders;
  /** The render recorder, if `render` was enabled; otherwise `null`. */
  recorder: canvasTest.Recorder | null;
}

/** RTL render result plus references into the worker tree the harness mounted. */
export interface RenderResult extends RTLRenderResult, Mounted {}

/** Options for {@link renderHook}: provider toggles plus standard RTL renderHook
 * options (minus `wrapper`, which the harness owns). */
export interface RenderHookOptions<Props> extends ProviderOptions {
  rtl?: Omit<RTLRenderHookOptions<Props>, "wrapper">;
}

/** RTL renderHook result plus references into the worker tree the harness mounted. */
export interface RenderHookResult<Result, Props>
  extends RTLRenderHookResult<Result, Props>, Mounted {}

const mount = (options: ProviderOptions): [FC<PropsWithChildren>, Mounted] => {
  const stack = buildStack(options);
  // With a render context on, a pointer sends to it as a canvas's does, with canvas
  // pixels starting at the top left of the document body.
  const body: RefObject<HTMLElement | null> | null =
    stack.providers.render == null ? null : { current: document.body };
  const Wrapper: FC<PropsWithChildren> = ({ children }) => (
    <Aether.Provider worker={stack.driver.mainSide} strictWriters>
      <Aether.Composite path={stack.basePath}>
        {body == null ? (
          children
        ) : (
          <Canvas.Pointer container={body}>{children}</Canvas.Pointer>
        )}
      </Aether.Composite>
    </Aether.Provider>
  );
  const { driver, providers, recorder } = stack;
  return [Wrapper, { root: driver.root, providers, recorder }];
};

/**
 * Renders a hook that suspends on a cold cache, resolving once its render commits.
 * RTL's own `renderHook` never commits a tree that suspends during the initial render,
 * leaving `result.current` null forever. Never call this inside an `act` scope: the
 * commit it waits on cannot land until that scope exits.
 */
export const renderHookSuspended = async <Result, Props>(
  useHook: (props: Props) => Result,
  options?: RTLRenderHookOptions<Props>,
): Promise<RTLRenderHookResult<Result, Props>> => {
  let committed = false;
  const Tracked = (props: Props): Result => {
    const result = useHook(props);
    useEffect(() => {
      committed = true;
    }, []);
    return result;
  };
  let rendered!: RTLRenderHookResult<Result, Props>;
  // An async act drains microtasks and React work, but not a fetch still in flight, so
  // the commit is waited on rather than assumed.
  await act(async () => {
    rendered = rtlRenderHook(Tracked, options);
  });
  await waitFor(() => {
    if (!committed) throw new Error("the suspended render never committed");
  });
  return rendered;
};

/** The hooks of a record that {@link expectRename} renames. */
export interface Renameable<K> {
  use: (params: { key: K }) => { name: string } | null | undefined;
  useRename: () => {
    updateAsync: (params: { key: K; name: string }) => Promise<unknown>;
  };
}

/**
 * Renames the record from the name from to the name to through useRename, and waits
 * until the record that use reads holds the new name.
 */
export const expectRename = async <K,>(
  { use, useRename }: Renameable<K>,
  wrapper: FC<PropsWithChildren>,
  key: K,
  from: string,
  to: string,
): Promise<void> => {
  const useRenamed = () => ({ retrieve: use({ key }), rename: useRename() });
  const { result } = await renderHookSuspended(useRenamed, { wrapper });
  await waitFor(() => expect(result.current.retrieve).not.toBeNull());
  expect(result.current.retrieve?.name).toEqual(from);
  await act(async () => {
    await result.current.rename.updateAsync({ key, name: to });
  });
  await waitFor(() => expect(result.current.retrieve?.name).toEqual(to));
};

/**
 * Render a React component with a Synnax provider stack already mounted on the worker
 * side, so the component's Aether hooks register under the stack without the test
 * scaffolding a multi-level provider tree by hand. Use this for tests that exercise the
 * React + worker boundary (clicks, form input, dispatched actions). For pure
 * worker-side renderer testing, use `renderAether`.
 */
export const render = (ui: ReactElement, options: RenderOptions = {}): RenderResult => {
  const { rtl, ...providerOptions } = options;
  const [Wrapper, mounted] = mount(providerOptions);
  return { ...rtlRender(ui, { ...(rtl ?? {}), wrapper: Wrapper }), ...mounted };
};

/**
 * Renders ui in a suspense boundary that shows loading while ui suspends, and flushes
 * the first render.
 */
export const renderSuspendable = async (
  ui: ReactElement,
  Wrapper: FC<PropsWithChildren>,
  loading: ReactNode = null,
): Promise<RTLRenderResult> => {
  let utils!: RTLRenderResult;
  await act(async () => {
    utils = rtlRender(
      <Wrapper>
        <Errors.SuspenseBoundary loading={loading}>{ui}</Errors.SuspenseBoundary>
      </Wrapper>,
    );
  });
  return utils;
};

/**
 * Warms the store through use, then expects a new render of use to show the name of
 * the record at once, without suspending.
 */
export const expectCachedRender = async <K,>(
  use: Renameable<K>["use"],
  wrapper: FC<PropsWithChildren>,
  key: K,
  name: string,
): Promise<void> => {
  const useRecord = () => use({ key });
  const warm = await renderHookSuspended(useRecord, { wrapper });
  await waitFor(() => expect(warm.result.current).toBeDefined());
  const Display = (): ReactElement => (
    <span data-testid="name">{use({ key })?.name}</span>
  );
  const utils = await renderSuspendable(
    <Display />,
    wrapper,
    <span data-testid="fallback" />,
  );
  expect(utils.queryByTestId("fallback")).toBeNull();
  expect(utils.queryByTestId("name")?.textContent).toBe(name);
};

/**
 * Renders a component that calls only useHook in a suspense boundary, and waits until
 * the hook resolves. A suspending hook that other hooks follow trips a React 19
 * concurrent replay warning, so the component calls no other hook.
 */
export const renderResolved = async (
  useHook: () => void,
  Wrapper: FC<PropsWithChildren>,
): Promise<RTLRenderResult> => {
  const Resolved = (): ReactElement => {
    useHook();
    return <div data-testid="resolved" />;
  };
  const utils = await renderSuspendable(<Resolved />, Wrapper);
  await within(utils.container).findByTestId("resolved");
  return utils;
};

/** Checks that a component that calls useHook renders without suspending. */
export const expectNoSuspend = async (
  useHook: () => void,
  Wrapper: FC<PropsWithChildren>,
): Promise<void> => {
  const Probe = (): ReactElement => {
    useHook();
    return <div data-testid="ready" />;
  };
  const utils = await renderSuspendable(
    <Probe />,
    Wrapper,
    <div data-testid="fallback" />,
  );
  expect(utils.queryByTestId("fallback")).toBeNull();
  expect(utils.queryByTestId("ready")).toBeTruthy();
};

/** Renders a hook under the provider stack that {@link render} mounts. */
export const renderHook = <Result, Props>(
  useHook: (props: Props) => Result,
  options: RenderHookOptions<Props> = {},
): RenderHookResult<Result, Props> => {
  const { rtl, ...providerOptions } = options;
  const [Wrapper, mounted] = mount(providerOptions);
  return {
    ...rtlRenderHook(useHook, { ...(rtl ?? {}), wrapper: Wrapper }),
    ...mounted,
  };
};
