// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, Synnax as Client } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Panel, Synnax } from "@synnaxlabs/pluto";
import type { FC, PropsWithChildren, ReactElement, ReactNode } from "react";

export interface ScopeProps extends PropsWithChildren {
  /** The cluster key of the Core that the children work on. */
  core: string;
  /** Shows while the Core is out of reach. Default: a line that says so. */
  fallback?: ReactNode;
}

/** Points the client, the telemetry, and the control of its children at a Core. */
export interface Scope extends FC<ScopeProps> {}

const [ScopeContext, useScope] = context.create<Scope | null>({
  defaultValue: null,
  displayName: "CoreScope.ScopeContext",
});

// The composition root provides the scope, so nothing here knows how a Core is reached.
export { ScopeContext };

const [KeyContext, useKeyContext] = context.create<string | null>({
  defaultValue: null,
  displayName: "CoreScope.KeyContext",
});

/**
 * Returns the cluster key of the Core that the caller works on, or null for the Core of
 * the window. What a person opens from here lives on that Core.
 */
export const useKey = (): string | null => useKeyContext();

export interface ProviderProps extends PropsWithChildren, Pick<ScopeProps, "fallback"> {
  /** The cluster key of the Core, or null for the Core of the window. */
  core: string | null;
}

/** Points its children at a Core. Null leaves them on the Core of the window. */
export const Provider = ({ core, fallback, children }: ProviderProps): ReactElement => {
  const Scope = useScope();
  if (core == null || Scope == null) return <>{children}</>;
  return (
    <Scope core={core} fallback={fallback}>
      <KeyContext value={core}>{children}</KeyContext>
    </Scope>
  );
};

/** Points its children at the Core that has the resource of the current tab. */
export const Tab = ({
  fallback,
  children,
}: Omit<ProviderProps, "core">): ReactElement => (
  <Provider core={Panel.useTabCore()} fallback={fallback}>
    {children}
  </Provider>
);

/** A project of a linked Core that shows as one with the selected project. */
export interface Partner {
  /** The cluster key of the Core. */
  core: string;
  client: Client;
  project: project.Key;
}

const [PartnersContext, usePartnersContext] = context.create<Partner[]>({
  defaultValue: [],
  displayName: "CoreScope.PartnersContext",
});

export { PartnersContext };

/** Returns the projects of linked Cores that show as one with the selected project. */
export const usePartners = (): Partner[] => usePartnersContext();

export interface PageProps extends PropsWithChildren {
  core: string;
  client: Client;
}

/**
 * Points its children at a Core on the page only. For rows and menus, which read
 * records and draw no telemetry.
 */
export const Page = ({ core, client, children }: PageProps): ReactElement => (
  <Synnax.PageProvider client={client}>
    <KeyContext value={core}>{children}</KeyContext>
  </Synnax.PageProvider>
);
