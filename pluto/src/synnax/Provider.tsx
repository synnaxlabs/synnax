// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, type link, Synnax, type SynnaxParams } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { useCombinedStateAndRef, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Status } from "@synnaxlabs/lyra/status";
import { record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import * as z from "zod";

import { Aether } from "@/aether";
import { Errors } from "@/errors";
import { synnax } from "@/synnax/aether";
import { Pool } from "@/synnax/aether/pool";

interface State {
  client: Synnax | null;
  /** The clients of the linked Cores, which use the login of the client. */
  pool: Pool | null;
  /** The params that the client was built from. */
  params: SynnaxParams | null;
  status: connection.Status;
}

const ZERO_STATE: State = {
  client: null,
  pool: null,
  params: null,
  status: connection.DEFAULT_STATUS,
};

// The status changes on each connection check. Its own context keeps that change from
// re-rendering every reader of the client.
const [ClientContext, useClientContext] = context.create<Synnax | null>({
  defaultValue: null,
  displayName: "Synnax.ClientContext",
});

const [StatusContext, useStatusContext] = context.create<connection.Status>({
  defaultValue: connection.DEFAULT_STATUS,
  displayName: "Synnax.StatusContext",
});

export const use = (): Synnax | null => useClientContext();

const [WindowContext, useWindowContext] = context.create<Synnax | null>({
  defaultValue: null,
  displayName: "Synnax.WindowContext",
});

/**
 * Returns the client of the Core that the window works on, also inside a
 * {@link LinkedProvider}. The panels of the window live on that Core.
 */
export const useWindow = (): Synnax | null => {
  const window = useWindowContext();
  const client = useClientContext();
  return window ?? client;
};

/** Returns the client of the window when onWindow is true, else the nearest client. */
export const useOn = (onWindow: boolean): Synnax | null => {
  const nearest = use();
  const window = useWindow();
  return onWindow ? window : nearest;
};

const [PoolContext, usePoolContext] = context.create<Pool | null>({
  defaultValue: null,
  displayName: "Synnax.PoolContext",
});

const [CurrentContext, useIsCurrent] = context.create<boolean>({
  defaultValue: true,
  displayName: "Synnax.CurrentContext",
});

/** Returns the page client only while it belongs to the selected Core. */
export const useCurrent = (): Synnax | null => {
  const client = useClientContext();
  return useIsCurrent() ? client : null;
};

export const useConnectionStatus = (): connection.Status => useStatusContext();

const [UnreachableContext, useUnreachableContext] = context.create<boolean>({
  defaultValue: false,
  displayName: "Synnax.UnreachableContext",
});

/**
 * Returns whether the Core is out of reach. It turns true when the connection gives up
 * on the Core, and stays true through each retry until the Core answers.
 */
export const useUnreachable = (): boolean => useUnreachableContext();

interface StatusProviderProps extends PropsWithChildren {
  status: connection.Status;
}

const StatusProvider = ({ status, children }: StatusProviderProps): ReactElement => {
  const [held, setHeld] = useState(false);
  // A retry passes through loading before it fails again, so loading decides nothing.
  const unreachable =
    status.variant === "loading" ? held : reasonOf(status) === "unreachable";
  if (unreachable !== held) setHeld(unreachable);
  return (
    <StatusContext value={status}>
      <UnreachableContext value={unreachable}>{children}</UnreachableContext>
    </StatusContext>
  );
};

export interface ClientProviderProps extends PropsWithChildren {
  client: Synnax;
}

/**
 * Gives its children the client of another Core, such as a linked one, and the status
 * of its connection. The worker keeps the client of the page, so live values under it
 * still come from the Core of the page. The caller closes the client.
 */
export const ClientProvider = ({
  client,
  children,
}: ClientProviderProps): ReactElement => {
  const { connection: handle } = client;
  const status = useSyncExternalStore(
    (notify) => handle.onChange(notify),
    () => handle.status,
  );
  return (
    <ClientContext value={client}>
      <CurrentContext value>
        <StatusProvider status={status}>{children}</StatusProvider>
      </CurrentContext>
    </ClientContext>
  );
};

export interface ConnParams extends SynnaxParams {
  /**
   * When a login last opened a session. A new value replaces the client, because a
   * session cookie changes hands without changing any other parameter.
   */
  lastLogin?: number;
}

export interface ProviderProps extends PropsWithChildren {
  connParams?: ConnParams;
}

export const CLOCK_SKEW_EXCEEDED = "clockSkewExceeded";

export const clockSkewDetailsSchema = z.object({
  type: z.string(),
  clockSkew: z.number(),
});

// The Core whose clock this machine's clock disagrees with, or null when in sync.
const skewedCluster = ({ details }: connection.Status): string | null =>
  details.clockSkewExceeded ? details.clusterKey : null;

const addClockSkewStatus = (
  addStatus: Status.Adder,
  prev: connection.Status,
  next: connection.Status,
): void => {
  const cluster = skewedCluster(next);
  if (cluster === skewedCluster(prev)) return;
  if (cluster == null) {
    addStatus({
      variant: "success",
      message: "Clock skew resolved",
      description: "This machine's clock is back in sync with the Core.",
    });
    return;
  }
  const skew = next.details.clockSkew;
  const direction = skew.valueOf() > 0n ? "ahead of" : "behind";
  addStatus<typeof clockSkewDetailsSchema>({
    variant: "warning",
    message: "Clock skew detected",
    description:
      `This machine's clock is ${direction} the Core ` +
      `by about ${skew.abs().toString()}. This can cause ` +
      `issues with time-series data. Synchronize your system clock.`,
    details: {
      type: CLOCK_SKEW_EXCEEDED,
      clockSkew: Number(skew.valueOf()),
    },
  });
};

const reasonOf = (status: connection.Status): connection.Reason | undefined =>
  status.variant === "error" ? status.details.reason : undefined;

// A client that the Core does not authenticate is logged out. The login surface shows
// why, so it is not a failure to report.
const loggedOut = (status: connection.Status): boolean => reasonOf(status) === "auth";

interface TestProviderProps extends PropsWithChildren {
  client: Synnax | null;
  status?: connection.Status;
}

export const TestProvider = ({
  children,
  client,
  status,
}: TestProviderProps): ReactElement => {
  const { path } = Aether.useUnidirectional({
    type: synnax.Provider.TYPE,
    schema: synnax.Provider.stateZ,
    state: { props: null },
  });
  return (
    <ClientContext value={client}>
      <StatusProvider status={status ?? connection.DEFAULT_STATUS}>
        <Aether.Composite path={path}>{children}</Aether.Composite>
      </StatusProvider>
    </ClientContext>
  );
};

export const Provider = ({
  children,
  connParams: connParamsProp,
}: ProviderProps): ReactElement => {
  // The client's lifetime keys on param content: a content-equal rewrite of
  // the params object (state hydration) must not tear down the connection.
  const connParams = useMemoDeepEqual(connParamsProp);
  const [state, setState, ref] = useCombinedStateAndRef<State>(ZERO_STATE);
  // Advances whenever the cluster may answer differently than it just did, which is
  // the cue for latched error boundaries to try again.
  const [resetKey, setResetKey] = useState(0);

  // The worker joins the page client's session instead of opening its own, so ending
  // the page's session ends the worker's access too.
  const { client: pageClient } = state;
  // for a moment after a switch, the page client still belongs to the previous Core
  const current =
    pageClient != null && connParams != null && state.params === connParams;
  const token =
    current && state.status.details.authenticated ? pageClient.auth.token : undefined;
  let workerParams: SynnaxParams | null = null;
  if (current && token != null) {
    const shared = {
      ...record.omit(
        connParams,
        "username",
        "password",
        "oidc",
        "token",
        "secure",
        "lastLogin",
      ),
      // resolved, so the worker joins over the same TLS choice as the page client
      insecure: pageClient.params.insecure,
    };
    workerParams =
      token === "" ? { ...shared, sessionCookie: true } : { ...shared, token };
  }
  const { path } = Aether.useUnidirectional({
    type: synnax.Provider.TYPE,
    schema: synnax.Provider.stateZ,
    state: { props: workerParams },
  });

  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();

  // Whether the last status added for the current client is not a success. A success
  // only replaces such a status, so a first connection adds none.
  const failureShownRef = useRef(false);

  const handleChange = (connStatus: connection.Status) => {
    const prev = ref.current.status;
    const changed =
      prev.variant !== connStatus.variant ||
      prev.message !== connStatus.message ||
      reasonOf(prev) !== reasonOf(connStatus);
    if (changed && loggedOut(connStatus)) {
      // the Core answered, so a failure on screen gives way to the login surface
      if (failureShownRef.current)
        addStatus({
          key: connStatus.key,
          name: connStatus.name,
          variant: "success",
          message: "Connected",
        });
      failureShownRef.current = false;
    } else if (
      changed &&
      (connStatus.variant !== "success" || failureShownRef.current)
    ) {
      addStatus(connStatus);
      failureShownRef.current = connStatus.variant !== "success";
    }
    addClockSkewStatus(addStatus, prev, connStatus);
    if (connStatus.details.epoch !== prev.details.epoch) setResetKey((key) => key + 1);
    setState((prev) => ({ ...prev, status: connStatus }));
  };
  // Read through refs, so a new callback does not rebuild the client.
  const handleChangeRef = useSyncedRef(handleChange);
  const handleErrorRef = useSyncedRef(handleError);

  useEffect(() => {
    if (connParams == null) {
      setState(ZERO_STATE);
      return;
    }
    const name = connParams.name ?? "";
    const client = new Synnax({
      ...connParams,
      onInternalError: (e) =>
        synnax.handleInternalError(handleErrorRef.current, e, name),
    });
    const pool = new Pool(client);
    setState({ client, pool, params: connParams, status: client.connection.status });
    setResetKey((key) => key + 1);
    failureShownRef.current = false;
    const detach = client.connection.onChange((connStatus) =>
      handleChangeRef.current(connStatus),
    );
    return () => {
      detach();
      pool.close();
      // Effect cleanup cannot await. The failure is logged rather than pushed
      // through handleError: a status for a client the user already left is noise.
      client.close().catch((e: unknown) => console.error("failed to close client", e));
      setState(ZERO_STATE);
    };
  }, [connParams]);

  return (
    <PoolContext value={state.pool}>
      <ClientContext value={pageClient}>
        <CurrentContext value={current}>
          <StatusProvider status={state.status}>
            <Errors.ResetProvider value={resetKey}>
              <Aether.Composite path={path}>{children}</Aether.Composite>
            </Errors.ResetProvider>
          </StatusProvider>
        </CurrentContext>
      </ClientContext>
    </PoolContext>
  );
};

export interface LinkedProviderProps extends PropsWithChildren {
  /** The key of the link that leads to the Core. */
  link: link.Key;
}

interface LinkedState {
  client: Synnax;
  status: connection.Status;
}

/**
 * Gives its children the client of a linked Core, on the page and in the worker. All
 * providers of one Core share one client. It reports no status of the connection.
 */
export const LinkedProvider = ({
  link,
  children,
}: LinkedProviderProps): ReactElement | null => {
  const pool = usePoolContext();
  const window = useWindow();
  const [state, setState] = useState<LinkedState | null>(null);
  const [resetKey, setResetKey] = useState(0);
  const { path } = Aether.useUnidirectional({
    type: synnax.LinkedProvider.TYPE,
    schema: synnax.LinkedProvider.stateZ,
    state: { link },
  });
  useLayoutEffect(() => {
    if (pool == null) return;
    const client = pool.acquire(link);
    let { epoch } = client.connection.status.details;
    setState({ client, status: client.connection.status });
    const detach = client.connection.onChange((status) => {
      if (status.details.epoch !== epoch) setResetKey((key) => key + 1);
      epoch = status.details.epoch;
      setState({ client, status });
    });
    return () => {
      detach();
      setState(null);
      pool.release(link);
    };
  }, [pool, link]);
  if (state == null) return null;
  return (
    <WindowContext value={window}>
      <ClientContext value={state.client}>
        <StatusProvider status={state.status}>
          <Errors.ResetProvider value={resetKey}>
            <Aether.Composite path={path}>{children}</Aether.Composite>
          </Errors.ResetProvider>
        </StatusProvider>
      </ClientContext>
    </WindowContext>
  );
};

export interface PageProviderProps extends PropsWithChildren {
  client: Synnax;
}

/**
 * Gives its children the client of another Core on the page only, for parts that read
 * records and draw no telemetry. A {@link LinkedProvider} also reaches the worker.
 */
export const PageProvider = ({ client, children }: PageProviderProps): ReactElement => {
  const window = useWindow();
  return (
    <WindowContext value={window}>
      <ClientContext value={client}>{children}</ClientContext>
    </WindowContext>
  );
};

/** Returns the client of each linked Core, by the key of its link. */
export const useLinked = (links: link.Key[]): ReadonlyMap<link.Key, Synnax> => {
  const pool = usePoolContext();
  const keys = useMemoDeepEqual(links);
  const [clients, setClients] = useState<ReadonlyMap<link.Key, Synnax>>(
    () => new Map(),
  );
  useEffect(() => {
    if (pool == null) return;
    setClients(new Map(keys.map((key) => [key, pool.acquire(key)])));
    return () => {
      setClients(new Map());
      keys.forEach((key) => pool.release(key));
    };
  }, [pool, keys]);
  return clients;
};
