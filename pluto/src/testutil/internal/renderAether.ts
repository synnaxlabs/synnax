// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UnexpectedError } from "@synnaxlabs/client";
import { type record, state, type xy } from "@synnaxlabs/x";
import { afterEach, expect, it } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import {
  buildStack,
  type MountedProviders,
  type ProviderOptions,
} from "@/testutil/providers";
import { canvasTest } from "@/vis/render/testutil";

/** Initial state for a child mounted under the component under test. */
export interface MountChild {
  type: string;
  state: record.Unknown;
  /** Children to mount under the child. */
  children?: Record<string, MountChild>;
}

/** Constructor + static-schema shape every component passed to {@link renderAether}
 * must satisfy. The state schema is read for typing only (the Leaf parses incoming
 * state itself), and is accepted under either the `stateZ` or `z` static — both
 * conventions exist in the codebase. */
export type ComponentClass = {
  TYPE: string;
  new (props: aether.ComponentConstructorProps): aether.Component;
} & ({ stateZ: z.ZodType<record.Unknown> } | { z: z.ZodType<record.Unknown> });

/** The Zod state schema declared on a {@link ComponentClass}, read from either the `z`
 * or `stateZ` static. */
export type SchemaOf<C extends ComponentClass> = C extends {
  z: infer Z extends z.ZodType<record.Unknown>;
}
  ? Z
  : C extends { stateZ: infer Z extends z.ZodType<record.Unknown> }
    ? Z
    : never;

/** Handle returned by {@link renderAether}. `component` is typed as the concrete class
 * instance, so its public methods and fields are callable directly and fully typed —
 * e.g. `h.component.onMouseDown()` — with no casts. */
export interface Handle<C extends ComponentClass> {
  /** The component under test, typed as its concrete class. Call its methods directly
   * to drive behavior. */
  readonly component: InstanceType<C>;
  /** Current parsed state of the component under test. */
  readonly state: z.infer<SchemaOf<C>>;
  /** Replace the component's state. Accepts a value or a `(prev) => next` setter; the
   * result is parsed against the component's schema. */
  setState(next: state.SetArg<z.infer<SchemaOf<C>>>): void;
  /**
   * Create or replace a child of the component under test. `type` must be registered.
   */
  setChildState(key: string, type: string, childState: record.Unknown): void;
  /** Delete the component at path, which starts at a child of the one under test. */
  deleteChild(...path: string[]): void;
  /** Look up a child instance by key. The `T` cast is unchecked; align it with the
   * registered class. */
  child<T extends aether.Component = aether.Component>(key: string): T;
  /** Provider instances in the stack, exposed for direct manipulation. */
  readonly providers: MountedProviders;
  /**
   * Moves the canvas pointer over the component under test, in canvas pixels, or off
   * the canvas with null.
   * @throws {Error} if the render provider is off.
   */
  point: (position: xy.XY | null) => void;
  /** Tear down the tree early. Mounts are torn down automatically after each test, so
   * this is only needed to assert teardown behavior or to release before the test ends.
   * Idempotent. */
  unmount(): void;
}

/** Options for {@link renderAether}. `state` is typed as the schema's input, so
 * fields with Zod defaults may be omitted. Provider toggles come from
 * {@link ProviderOptions}. */
export interface RenderAetherOptions<C extends ComponentClass> extends ProviderOptions {
  state: z.input<SchemaOf<C>>;
  /** Instance key for the component under test. Defaults to the component's TYPE. */
  key?: string;
  /** Initial children to mount under the component under test. */
  children?: Record<string, MountChild>;
}

// Active mounts awaiting teardown. Each renderAether registers its disposer here and
// the afterEach below tears them all down, so tests never leak provider trees or telem
// subscriptions (mirrors @testing-library/react's auto-cleanup). h.unmount() disposes
// early and deregisters.
const pendingTeardowns = new Set<() => void>();

afterEach(() => {
  for (const teardown of pendingTeardowns) teardown();
  pendingTeardowns.clear();
});

/**
 * Mount an Aether component on the worker side, wrapped in a Synnax provider stack.
 * Builds the chain `Root → [alamos → status → synnax → theming → series → telem →
 * render] → <component>`, including only the providers enabled in
 * {@link ProviderOptions} (all on by default except `render`). Every level runs its
 * real `afterUpdate` lifecycle and propagates context the way production does; the test
 * never wires `parent` by hand. The mount is torn down automatically after each test.
 * To assert on draw calls, create a recorder and pass it as `render`, then assert on
 * that reference — the same fixture pattern as `telemTest.sink()` / `source()`. For
 * tests that exercise the React + worker boundary, use `render` instead.
 */
export const renderAether = <C extends ComponentClass>(
  Component: C,
  options: RenderAetherOptions<C>,
): Handle<C> => {
  type S = SchemaOf<C>;
  const {
    state: initialState,
    key = Component.TYPE,
    children = {},
    ...providerOptions
  } = options;

  const stack = buildStack({
    ...providerOptions,
    registry: { ...providerOptions.registry, [Component.TYPE]: Component },
  });

  const componentPath = [...stack.basePath, key];
  stack.driver.update(componentPath, Component.TYPE, initialState as record.Unknown);

  const mountUnder = (path: string[], under: Record<string, MountChild>): void => {
    for (const [childKey, child] of Object.entries(under)) {
      const childPath = [...path, childKey];
      stack.driver.update(childPath, child.type, child.state);
      mountUnder(childPath, child.children ?? {});
    }
  };
  mountUnder(componentPath, children);

  const component = stack.driver.find<InstanceType<C>>(componentPath);
  // Component (the public type) and Leaf<S> (typed state access) are two views of the
  // same instance; alias once so state reads below need no further assertion.
  const leaf = component as aether.Leaf<S>;

  let disposed = false;
  const unmount = (): void => {
    if (disposed) return;
    disposed = true;
    pendingTeardowns.delete(unmount);
    stack.driver.delete([aetherTest.ROOT_KEY]);
  };
  pendingTeardowns.add(unmount);

  return {
    component,
    get state(): z.infer<S> {
      return leaf.state;
    },
    setState(next: state.SetArg<z.infer<S>>): void {
      stack.driver.update(
        componentPath,
        Component.TYPE,
        state.resolve(next, leaf.state),
      );
    },
    setChildState(childKey, type, childState) {
      stack.driver.update([...componentPath, childKey], type, childState);
    },
    deleteChild(...path) {
      stack.driver.delete([...componentPath, ...path]);
    },
    child<T extends aether.Component = aether.Component>(childKey: string): T {
      const composite = component as aether.Composite<S>;
      const found = composite.getChild(childKey);
      if (found == null)
        throw new UnexpectedError(
          `[renderAether] child ${childKey} not found on ${Component.TYPE}`,
        );
      return found as T;
    },
    providers: stack.providers,
    point: (position) => {
      const { render } = stack.providers;
      if (render == null) throw new Error("[renderAether] point needs render on");
      render.pointer.set(
        position == null
          ? { position, target: null }
          : { position, target: componentPath },
      );
    },
    unmount,
  };
};

/**
 * Describes how a view asks for the renders of its children: a data render at low
 * priority, a layout render at high priority, and a tool render at the priority the
 * child asks for.
 * @param state - The state that mounts the view.
 */
export const describeChildRenders = <C extends ComponentClass>(
  Component: C,
  state: z.input<SchemaOf<C>>,
): void => {
  const mount = () => {
    const recorder = canvasTest.record();
    const h = renderAether(Component, {
      state,
      render: recorder,
      registry: { [canvasTest.Requester.TYPE]: canvasTest.Requester },
      children: { r: { type: canvasTest.Requester.TYPE, state: {} } },
    });
    recorder.clear();
    return { h, recorder };
  };

  it.each([
    ["data", "low"],
    ["layout", "high"],
  ] as const)(
    "asks for a %s render from a child at %s priority",
    (reason, priority) => {
      const { h, recorder } = mount();
      h.setChildState("r", canvasTest.Requester.TYPE, { reason });
      expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({ priority, reason });
    },
  );

  it.each([
    ["the view's requestor", false],
    ["its own requestor", true],
  ] as const)(
    "asks for a tool render at the low priority that a child asks for through %s",
    (_, keyed) => {
      const { h, recorder } = mount();
      h.setChildState("r", canvasTest.Requester.TYPE, {
        reason: "tool",
        priority: "low",
        keyed,
      });
      expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({
        priority: "low",
        reason: "tool",
      });
    },
  );
};
