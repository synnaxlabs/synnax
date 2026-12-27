// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Color } from "@synnaxlabs/lyra/color";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Aether, Errors, Synnax } from "@synnaxlabs/pluto";
import {
  type Context,
  type PropsWithChildren,
  type ReactNode,
  use,
  useLayoutEffect,
  useSyncExternalStore,
} from "react";
import { ReactReduxContext } from "react-redux";

import { Session } from "@/session";

// Everything that a part of the window reads from the Core it belongs to. A context
// that is missing here comes from the wrong Core, and nothing reports it.
const CONTEXTS = [
  ReactReduxContext,
  Session.Linked.CoreContext,
  Session.SettledContext,
  ...Session.Modals.CONTEXTS,
  ...Synnax.CONTEXTS,
  ...Errors.CONTEXTS,
  ...Aether.CONTEXTS,
  ...Color.CONTEXTS,
  ...Haul.CONTEXTS,
] as Context<unknown>[];

const published = new Map<string, unknown[]>();
const listeners = new Set<() => void>();

const subscribe = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

const publish = (key: string, values: unknown[] | undefined): void => {
  if (values == null) published.delete(key);
  else published.set(key, values);
  listeners.forEach((listener) => listener());
};

/** Makes the contexts of the enclosing Core available to a {@link Bridge}. */
export const Publish = (): null => {
  "use no memo"; // reads a fixed list of contexts in a loop
  const key = Session.Linked.useKey();
  const values = CONTEXTS.map((context) => use(context));
  useLayoutEffect(() => publish(key, values), [key, ...values]);
  useLayoutEffect(() => () => publish(key, undefined), [key]);
  return null;
};

export interface BridgeProps extends PropsWithChildren {
  /** The key of the Core that the children belong to. */
  core: string;
}

/**
 * Gives its children the contexts of another Core, in a place that several Cores share,
 * such as a list of search results. Renders nothing until the Core publishes them.
 */
export const Bridge = ({ core, children }: BridgeProps): ReactNode => {
  const own = Session.Linked.useKey();
  const values = useSyncExternalStore(subscribe, () => published.get(core));
  if (own === core) return children;
  if (values == null) return null;
  return CONTEXTS.reduceRight<ReactNode>(
    (child, Provider, i) => <Provider value={values[i]}>{child}</Provider>,
    children,
  );
};
