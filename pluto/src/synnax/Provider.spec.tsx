// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  connection,
  InvalidTokenError,
  type Synnax as Client,
  type SynnaxParams,
} from "@synnaxlabs/client";
import { createSeverableProxy, testClientParams } from "@synnaxlabs/client/testutil";
import { Status as Base } from "@synnaxlabs/lyra/status";
import { disableActEnvironment } from "@synnaxlabs/lyra/testutil";
import { id, TimeSpan } from "@synnaxlabs/x";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { Status } from "@/status";
import { status } from "@/status/aether";
import { Synnax } from "@/synnax";
import { synnax } from "@/synnax/aether";
import { createAetherProvider } from "@/testutil";

const PROBE_TYPE = "SynnaxProbe";

const probeStateZ = z.object({});

const createProbe = (seen: Array<Client | null>) =>
  class Probe extends aether.Leaf<typeof probeStateZ> {
    static readonly TYPE = PROBE_TYPE;
    override schema = probeStateZ;

    override afterUpdate(ctx: aether.Context): void {
      seen.push(synnax.use(ctx));
    }

    override afterDelete(): void {}
  };

const ProbeComponent = (): null => {
  Aether.useLifecycle({ type: PROBE_TYPE, schema: probeStateZ, initialState: {} });
  return null;
};

const PageClient = ({ onClient }: { onClient: (c: Client | null) => void }): null => {
  onClient(Synnax.use());
  return null;
};

const AetherProvider = createAetherProvider({
  ...synnax.REGISTRY,
  ...status.REGISTRY,
});

interface Clients {
  page: Client;
  worker: Client;
  unmount: () => void;
}

/** Renders a page client and the worker client that joins it, and waits for both. */
const renderClients = async (
  connParams: SynnaxParams,
  strictWriters = false,
): Promise<Clients> => {
  const seen: Array<Client | null> = [];
  const { mainSide } = aetherTest.createDriver({
    ...synnax.REGISTRY,
    ...status.REGISTRY,
    [PROBE_TYPE]: createProbe(seen),
  });
  let page: Client | null = null;
  const { unmount } = render(
    <Aether.Provider worker={mainSide} strictWriters={strictWriters}>
      <Status.Aggregator log={() => {}}>
        <Synnax.Provider connParams={connParams}>
          <PageClient onClient={(c) => (page = c)} />
          <ProbeComponent />
        </Synnax.Provider>
      </Status.Aggregator>
    </Aether.Provider>,
  );
  await waitFor(() => expect(seen.at(-1)).toBeDefined());
  await waitFor(() => expect(seen.at(-1)).not.toBeNull());
  const worker = seen.at(-1);
  if (worker == null || page == null) throw new Error("expected both clients");
  const pageClient: Client = page;
  return { page: pageClient, worker, unmount };
};

describe("Synnax.Provider", () => {
  it("should have the worker join the page client's session", async () => {
    disableActEnvironment();
    const { page, worker, unmount } = await renderClients(testClientParams(), true);
    await worker.connect();
    expect(worker.auth.session?.key).toEqual(page.auth.session?.key);
    unmount();
  });

  it("should share the session with a page client built with secure false", async () => {
    disableActEnvironment();
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const { insecure: _, ...address } = testClientParams();
    const { page, worker, unmount } = await renderClients({
      ...address,
      secure: false,
    });
    expect(worker.params.insecure).toBe(true);
    await worker.connect();
    expect(worker.auth.session?.key).toEqual(page.auth.session?.key);
    unmount();
    warn.mockRestore();
  });

  it("should not hand the worker one Core's token for another Core", async () => {
    disableActEnvironment();
    const seen: Array<Client | null> = [];
    const { mainSide } = aetherTest.createDriver({
      ...synnax.REGISTRY,
      ...status.REGISTRY,
      [PROBE_TYPE]: createProbe(seen),
    });
    const pages: Client[] = [];
    const connParams = testClientParams();
    const Tree = ({ host }: { host: string }): ReactElement => (
      <Aether.Provider worker={mainSide} strictWriters>
        <Status.Aggregator log={() => {}}>
          <Synnax.Provider connParams={{ ...connParams, host }}>
            <PageClient onClient={(c) => c != null && pages.push(c)} />
            <ProbeComponent />
          </Synnax.Provider>
        </Status.Aggregator>
      </Aether.Provider>
    );
    const sessionOf = (host: string): string | undefined =>
      pages.findLast((p) => p.params.host === host)?.auth.session?.key;
    const { rerender, unmount } = render(<Tree host="localhost" />);
    await waitFor(() => expect(seen.at(-1)?.params.host).toEqual("localhost"));
    const first = sessionOf("localhost");
    rerender(<Tree host="127.0.0.1" />);
    await waitFor(() => expect(seen.at(-1)?.params.host).toEqual("127.0.0.1"));
    const second = sessionOf("127.0.0.1");
    expect(second).not.toEqual(first);
    const worker = seen.at(-1);
    if (worker == null) throw new Error("expected a worker client");
    await worker.connect();
    expect(worker.auth.session?.key).toEqual(second);
    unmount();
  });

  describe("status", () => {
    const CONNECTED: connection.Status = {
      ...connection.DEFAULT_STATUS,
      variant: "success",
      message: "Connected",
    };
    const createStatusWrapper = () => {
      const control: { set: (status: connection.Status) => void } = { set: () => {} };
      const Holder = ({ children }: PropsWithChildren): ReactElement => {
        const [status, setStatus] = useState(connection.DEFAULT_STATUS);
        control.set = setStatus;
        return (
          <Synnax.TestProvider client={null} status={status}>
            {children}
          </Synnax.TestProvider>
        );
      };
      const wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <AetherProvider>
          <Holder>{children}</Holder>
        </AetherProvider>
      );
      return { control, wrapper };
    };

    it("should not re-render a reader of the client when the status changes", () => {
      const { control, wrapper } = createStatusWrapper();
      let renders = 0;
      const { unmount } = renderHook(
        () => {
          renders += 1;
          return Synnax.use();
        },
        { wrapper },
      );
      const before = renders;
      act(() => control.set(CONNECTED));
      expect(renders).toEqual(before);
      unmount();
    });

    it("should re-render a reader of the status when the status changes", () => {
      const { control, wrapper } = createStatusWrapper();
      const { result, unmount } = renderHook(Synnax.useConnectionStatus, { wrapper });
      expect(result.current).toBe(connection.DEFAULT_STATUS);
      act(() => control.set(CONNECTED));
      expect(result.current).toBe(CONNECTED);
      unmount();
    });

    describe("unreachable", () => {
      const LOADING: connection.Status = {
        ...connection.DEFAULT_STATUS,
        variant: "loading",
        message: "Reconnecting",
      };
      const createError = (reason: "unreachable" | "auth"): connection.Status => ({
        ...connection.DEFAULT_STATUS,
        variant: "error",
        message: "Failed",
        details: { ...connection.DEFAULT_STATUS.details, reason },
      });

      /** Applies each status in turn and returns what the hook gave after it. */
      const readAfter = (...statuses: connection.Status[]): boolean[] => {
        const { control, wrapper } = createStatusWrapper();
        const { result, unmount } = renderHook(Synnax.useUnreachable, { wrapper });
        const seen = statuses.map((status) => {
          act(() => control.set(status));
          return result.current;
        });
        unmount();
        return seen;
      };

      it("should hold through a retry until the Core answers", () => {
        expect(
          readAfter(createError("unreachable"), LOADING, CONNECTED, LOADING),
        ).toEqual([true, true, false, false]);
      });

      it("should end when the connection fails for another reason", () => {
        expect(
          readAfter(createError("unreachable"), LOADING, createError("auth"), LOADING),
        ).toEqual([true, true, false, false]);
      });

      it("should be false while a first connection loads", () => {
        expect(readAfter(LOADING)).toEqual([false]);
      });
    });
  });

  it("should keep its client when the error handler changes", () => {
    // A new log makes the aggregator hand out a new error handler.
    let log = (): void => {};
    const connParams = testClientParams();
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <AetherProvider>
        <Status.Aggregator log={log}>
          <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
        </Status.Aggregator>
      </AetherProvider>
    );
    const { result, rerender, unmount } = renderHook(Synnax.use, { wrapper });
    const client = result.current;
    expect(client).not.toBeNull();
    log = () => {};
    rerender();
    expect(result.current).toBe(client);
    unmount();
  });

  it("should add a status only when clock skew starts and when it ends", async () => {
    disableActEnvironment();
    // The page and worker clients both log the skew.
    vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.spyOn(console, "info").mockImplementation(() => {});
    let skew = TimeSpan.hours(1);
    let checks = 0;
    const realFetch = globalThis.fetch;
    // Shifts the time the real Core reports, so this machine's clock looks off by skew.
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const res = await realFetch(input, init);
      if (typeof input !== "string" || !input.endsWith("/connectivity/check"))
        return res;
      checks += 1;
      const body = (await res.text()).replace(
        /"node_time":"(\d+)"/,
        (_, t: string) => `"node_time":"${BigInt(t) - skew.valueOf()}"`,
      );
      return new Response(body, { status: res.status });
    });
    const passChecks = async (count: number): Promise<void> => {
      const target = checks + count;
      await waitFor(() => expect(checks).toBeGreaterThanOrEqual(target));
    };
    const connParams = {
      ...testClientParams(),
      connectivityPollFrequency: TimeSpan.milliseconds(20),
    };
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <AetherProvider>
        <Status.Aggregator log={() => {}}>
          <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
        </Status.Aggregator>
      </AetherProvider>
    );
    const { result, unmount } = renderHook(
      () => Base.useNotifications({ expiration: TimeSpan.minutes(1) }),
      { wrapper },
    );
    const withMessage = (message: string) =>
      result.current.statuses.filter((s) => s.message === message);
    await waitFor(() => expect(withMessage("Clock skew detected")).toHaveLength(1));
    skew = TimeSpan.hours(2);
    await passChecks(6);
    expect(withMessage("Clock skew detected")).toEqual([
      expect.objectContaining({ variant: "warning", count: 1 }),
    ]);
    skew = TimeSpan.ZERO;
    await waitFor(() => expect(withMessage("Clock skew resolved")).toHaveLength(1));
    await passChecks(6);
    expect(withMessage("Clock skew resolved")).toEqual([
      expect.objectContaining({ variant: "success", count: 1 }),
    ]);
    expect(withMessage("Clock skew detected")).toHaveLength(1);
    unmount();
    vi.restoreAllMocks();
  });

  describe("connected status", () => {
    // The proxy listens on this machine, even when the Core runs on another.
    const viaProxy = (port: number): Partial<SynnaxParams> => ({
      host: "localhost",
      port,
      retry: {
        baseInterval: TimeSpan.milliseconds(10),
        maxInterval: TimeSpan.milliseconds(50),
        scale: 1.5,
      },
    });

    const renderLive = (
      params: SynnaxParams,
      unreachableCause?: Synnax.ProviderProps["unreachableCause"],
    ) => {
      const control = { params, unreachableCause };
      const wrapper = ({ children }: PropsWithChildren): ReactElement => (
        <AetherProvider>
          <Status.Aggregator log={() => {}}>
            <Synnax.Provider
              connParams={control.params}
              unreachableCause={control.unreachableCause}
            >
              {children}
            </Synnax.Provider>
          </Status.Aggregator>
        </AetherProvider>
      );
      const { result, rerender, unmount } = renderHook(
        () => ({
          status: Synnax.useConnectionStatus(),
          notifications: Base.useNotifications({ expiration: TimeSpan.minutes(1) })
            .statuses,
        }),
        { wrapper },
      );
      const connected = () =>
        result.current.notifications.filter(
          ({ variant, message }) => variant === "success" && message === "Connected",
        );
      const waitForSuccess = async (): Promise<string> => {
        await waitFor(() => expect(result.current.status.variant).toEqual("success"), {
          timeout: 10000,
        });
        return result.current.status.key;
      };
      return { control, rerender, unmount, connected, waitForSuccess, result };
    };

    it("should not add a status when a client first connects", async () => {
      disableActEnvironment();
      const { connected, waitForSuccess, unmount } = renderLive(testClientParams());
      await waitForSuccess();
      expect(connected()).toEqual([]);
      unmount();
    });

    it("should not add a status when a new client replaces the last one", async () => {
      disableActEnvironment();
      const { control, rerender, connected, waitForSuccess, result, unmount } =
        renderLive(testClientParams());
      const first = await waitForSuccess();
      control.params = { ...control.params, name: "replaced" };
      rerender();
      await waitFor(() => expect(result.current.status.key).not.toEqual(first));
      await waitForSuccess();
      expect(connected()).toEqual([]);
      unmount();
    });

    const authFailures = (
      notifications: ReturnType<
        typeof renderLive
      >["result"]["current"]["notifications"],
    ) => notifications.filter(({ message }) => message === "Failed to authenticate");

    const waitForAuthError = async (
      result: ReturnType<typeof renderLive>["result"],
    ): Promise<void> => {
      await waitFor(
        () => {
          const { status } = result.current;
          expect(status.variant === "error" && status.details.reason).toEqual("auth");
        },
        { timeout: 10000 },
      );
    };

    it("should not add a status for a cookie client with no session cookie", async () => {
      disableActEnvironment();
      const { username: _, password: __, ...params } = testClientParams();
      const { result, unmount } = renderLive({ ...params, sessionCookie: true });
      await waitForAuthError(result);
      expect(authFailures(result.current.notifications)).toEqual([]);
      unmount();
    });

    it("should not add a status when the Core refuses a saved token", async () => {
      disableActEnvironment();
      const { username: _, password: __, ...params } = testClientParams();
      const { result, unmount } = renderLive({ ...params, token: "not-a-token" });
      await waitForAuthError(result);
      const { status, notifications } = result.current;
      expect(InvalidTokenError.matches(status.details.error)).toBe(true);
      expect(authFailures(notifications)).toEqual([]);
      unmount();
    });

    it("should clear a shown failure when a cookie client turns out logged out", async () => {
      disableActEnvironment();
      const proxy = await createSeverableProxy();
      await proxy.sever();
      const { username: _, password: __, ...params } = testClientParams();
      const { connected, result, unmount } = renderLive({
        ...params,
        sessionCookie: true,
        ...viaProxy(proxy.port),
        connectivityPollFrequency: TimeSpan.milliseconds(20),
      });
      try {
        await waitFor(() => expect(result.current.status.variant).toEqual("error"), {
          timeout: 10000,
        });
        await proxy.restore();
        await waitForAuthError(result);
        await waitFor(() => expect(connected()).toHaveLength(1));
        expect(
          result.current.notifications.filter(({ variant }) => variant !== "success"),
        ).toEqual([]);
      } finally {
        unmount();
        await proxy.close();
      }
    }, 30000);

    it("should not add a status when the Core refuses a password", async () => {
      disableActEnvironment();
      const { result, unmount } = renderLive({
        ...testClientParams(),
        password: `wrong-${id.create()}`,
      });
      await waitForAuthError(result);
      expect(authFailures(result.current.notifications)).toEqual([]);
      unmount();
    });

    it("should give the cause that the caller knows until the Core answers", async () => {
      disableActEnvironment();
      const proxy = await createSeverableProxy();
      await proxy.sever();
      const cause = { message: "Proxy not running", description: "No module." };
      const { waitForSuccess, result, unmount } = renderLive(
        {
          ...testClientParams(),
          ...viaProxy(proxy.port),
          connectivityPollFrequency: TimeSpan.milliseconds(20),
        },
        cause,
      );
      try {
        await waitFor(() => expect(result.current.status).toMatchObject(cause));
        expect(result.current.notifications).toEqual([expect.objectContaining(cause)]);
        await proxy.restore();
        await waitForSuccess();
        expect(result.current.status.message).toEqual("Connected");
      } finally {
        unmount();
        await proxy.close();
      }
    }, 30000);

    it("should give a cause that comes after the client gave up", async () => {
      disableActEnvironment();
      const proxy = await createSeverableProxy();
      await proxy.sever();
      const cause = { message: "Proxy not running", description: "No module." };
      const { control, rerender, result, unmount } = renderLive({
        ...testClientParams(),
        ...viaProxy(proxy.port),
        connectivityPollFrequency: TimeSpan.milliseconds(20),
      });
      try {
        await waitFor(() => expect(result.current.status.variant).toEqual("error"), {
          timeout: 10000,
        });
        control.unreachableCause = cause;
        rerender();
        await waitFor(() => expect(result.current.status).toMatchObject(cause));
        expect(result.current.notifications).toEqual([expect.objectContaining(cause)]);
      } finally {
        unmount();
        await proxy.close();
      }
    }, 30000);

    it("should add one status when a first connection clears an error", async () => {
      disableActEnvironment();
      const proxy = await createSeverableProxy();
      await proxy.sever();
      const { connected, waitForSuccess, result, unmount } = renderLive({
        ...testClientParams(),
        ...viaProxy(proxy.port),
        connectivityPollFrequency: TimeSpan.milliseconds(20),
      });
      try {
        await waitFor(() => expect(result.current.status.variant).toEqual("error"), {
          timeout: 10000,
        });
        await proxy.restore();
        await waitForSuccess();
        expect(connected()).toEqual([expect.objectContaining({ count: 1 })]);
      } finally {
        unmount();
        await proxy.close();
      }
    }, 30000);

    it("should add one status when a lost connection comes back", async () => {
      disableActEnvironment();
      const proxy = await createSeverableProxy();
      const { connected, waitForSuccess, result, unmount } = renderLive({
        ...testClientParams(),
        ...viaProxy(proxy.port),
      });
      try {
        await waitForSuccess();
        await proxy.sever();
        await waitFor(() =>
          expect(result.current.status.variant).not.toEqual("success"),
        );
        expect(connected()).toEqual([]);
        await proxy.restore();
        await waitForSuccess();
        expect(connected()).toEqual([expect.objectContaining({ count: 1 })]);
      } finally {
        unmount();
        await proxy.close();
      }
    }, 30000);
  });

  it("should report a Core that goes away as unreachable until it comes back", async () => {
    disableActEnvironment();
    const proxy = await createSeverableProxy();
    const seen: boolean[] = [];
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <AetherProvider>
        <Status.Aggregator log={() => {}}>
          <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>
        </Status.Aggregator>
      </AetherProvider>
    );
    const connParams: SynnaxParams = {
      ...testClientParams(),
      host: "localhost",
      port: proxy.port,
      retry: {
        baseInterval: TimeSpan.milliseconds(10),
        maxInterval: TimeSpan.milliseconds(50),
        scale: 1.5,
      },
    };
    const { result, unmount } = renderHook(
      () => {
        const unreachable = Synnax.useUnreachable();
        if (seen.at(-1) !== unreachable) seen.push(unreachable);
        return Synnax.useConnectionStatus().variant;
      },
      { wrapper },
    );
    try {
      await waitFor(() => expect(result.current).toEqual("success"));
      await proxy.sever();
      await waitFor(() => expect(seen).toEqual([false, true]));
      await proxy.restore();
      await waitFor(() => expect(result.current).toEqual("success"));
      expect(seen).toEqual([false, true, false]);
    } finally {
      unmount();
      await proxy.close();
    }
  });

  it("should replace its client after a login that changes no other parameter", () => {
    let lastLogin = 1;
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <AetherProvider>
        <Status.Aggregator log={() => {}}>
          <Synnax.Provider
            connParams={{ host: "127.0.0.1", port: 1, sessionCookie: true, lastLogin }}
          >
            {children}
          </Synnax.Provider>
        </Status.Aggregator>
      </AetherProvider>
    );
    const { result, rerender, unmount } = renderHook(Synnax.use, { wrapper });
    const client = result.current;
    expect(client).not.toBeNull();
    rerender();
    expect(result.current).toBe(client);
    lastLogin = 2;
    rerender();
    expect(result.current).not.toBeNull();
    expect(result.current).not.toBe(client);
    unmount();
  });
});
