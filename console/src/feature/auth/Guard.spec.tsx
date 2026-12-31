// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  connection,
  installation,
  ProviderLinkedError,
  ProviderRefusedError,
  type Synnax as Client,
  user,
} from "@synnaxlabs/client";
import {
  createProxiedTestClient,
  createTestClient,
  createTestUser,
  FAST_RETRY,
  TEST_CREDENTIALS,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { Access, Credential, Synnax } from "@synnaxlabs/pluto";
import { expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import type { Runtime } from "@/session/runtime";

const mocks = vi.hoisted(
  (): {
    engine: "web" | "tauri";
    coreSelectable?: boolean;
    tlsProxyError?: Runtime.TLSProxyError;
  } => ({
    engine: "web",
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Auth } from "@/feature/auth";
import { Core } from "@/feature/core";
import { Core as PlatformCore } from "@/platform/core";
import {
  createHold,
  LOCAL_SUBJECT,
  type OIDCServer,
  serveOIDC,
} from "@/platform/core/server/testutil";
import { findButton } from "@/platform/modals/testutil";
import type { Trust } from "@/platform/trust";
import { Session } from "@/session";
import {
  CONNECTION_PARAMS,
  createCore,
  createCoreState,
} from "@/session/core/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  createSessionConsoleWrapper,
  createStatusConsoleWrapper,
  disableActEnvironment,
  expectProxyReason,
  pinLocationOrigin,
  renderSuspended,
  renderWithConsole,
  renderWithStatus,
  type TestStore,
  TLS_PROXY_ERROR,
} from "@/testutil";

const LOCAL = createCore("Local", { username: "", password: "" });
const CORE_KEY = LOCAL.key;
// a password typed in this page, which a Core on another origin needs to log in
const TYPED = { ...LOCAL, password: "seldon" };

const CoreState = (core = LOCAL): Session.Core.SliceState => ({
  ...Session.Core.ZERO_SLICE_STATE,
  cores: { [CORE_KEY]: core },
  order: [CORE_KEY],
});

const renderGuard = async (selected?: string, core = LOCAL): Promise<TestStore> => {
  const { store } = await renderWithConsole(
    <Auth.Guard>
      <span>authenticated content</span>
    </Auth.Guard>,
    {
      preloadedState: {
        [Session.Core.SLICE_NAME]: { ...CoreState(core), selected },
      },
    },
  );
  return store;
};

const DEAD_KEY = "dead";

const renderUnreachable = async (
  props: Partial<Session.Core.Core> = {},
): Promise<void> => {
  const { wrapper } = await createSessionConsoleWrapper({
    client: null,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        cores: {
          [DEAD_KEY]: createCore("Dead", {
            key: DEAD_KEY,
            host: "localhost",
            port: 9098,
            ...props,
          }),
        },
        order: [DEAD_KEY],
        selected: DEAD_KEY,
      },
    },
  });
  render(
    <Session.SettledProvider>
      <Auth.Guard>
        <Auth.ConnectionGuard>
          <span>authenticated content</span>
        </Auth.ConnectionGuard>
      </Auth.Guard>
    </Session.SettledProvider>,
    { wrapper },
  );
};

const submitCredentials = (username: string, password: string): void => {
  fireEvent.change(screen.getByLabelText("Username"), {
    target: { value: username },
  });
  fireEvent.change(screen.getByLabelText("Password"), {
    target: { value: password },
  });
  fireEvent.click(findButton("Log in"));
};

beforeEach(() => {
  mocks.engine = "web";
  mocks.coreSelectable = undefined;
});

describe("auth guard", () => {
  it("should render children when a Core is already selected", async () => {
    await renderGuard(CORE_KEY, TYPED);
    expect(screen.getByText("authenticated content")).toBeTruthy();
    expect(screen.queryByText("Log in")).toBeNull();
  });

  it("should render the login screen for a selected Core with no login", async () => {
    pinLocationOrigin("http://localhost:5173");
    await renderGuard(CORE_KEY);
    expect(screen.getAllByText("Log in").length).toBeGreaterThan(0);
    expect(screen.queryByText("authenticated content")).toBeNull();
  });

  it("should show Login with no failed connection on a dev server with no session", async () => {
    mocks.coreSelectable = true;
    pinLocationOrigin("http://localhost:5173");
    await renderGuard(CORE_KEY);
    await act(async () => {});
    expect(screen.getAllByText("Log in").length).toBeGreaterThan(0);
    expect(screen.queryByText("authenticated content")).toBeNull();
    expect(screen.queryByText("Failed to authenticate")).toBeNull();
  });

  it("should finish a browser login even when a Core is already selected", async () => {
    sessionStorage.setItem(
      "synnax-oidc-login",
      JSON.stringify({
        purpose: "login",
        core: CORE_KEY,
        provider: "company-sso",
        verifier: "verifier",
        nonce: "nonce",
        state: "state",
        redirectUri: "https://core.example.com/",
      }),
    );
    window.history.replaceState(null, "", "/?code=abc&state=state");
    onTestFinished(() => {
      sessionStorage.clear();
      window.history.replaceState(null, "", "/");
    });
    const store = await renderGuard(CORE_KEY);
    await waitFor(() =>
      expect(store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY].oidc).toEqual({
        provider: "company-sso",
        code: "abc",
        verifier: "verifier",
        nonce: "nonce",
        redirectUri: "https://core.example.com/",
      }),
    );
    expect(window.location.search).toBe("");
  });

  describe("a provider link's return", () => {
    const PROVIDER = "company-sso";
    const VERIFIER = "verifier";
    const REDIRECT_URI = "https://core.example.com/";
    const SECTION = "users";

    const SettingsSection = (): ReactElement => (
      <span>{`Settings section: ${Session.Nav.useSelectSection("settings")}`}</span>
    );

    const ProviderAccounts = (): ReactElement => {
      const { data } = Credential.OIDC.useResult({
        subject: user.resourceID(LOCAL_SUBJECT.key),
      });
      return <span>{`Provider accounts: ${data?.length ?? "none"}`}</span>;
    };

    const returnFromProvider = (
      search: string,
      core = CORE_KEY,
      subject = LOCAL_SUBJECT.key,
    ): void => {
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose: "link",
          subject,
          core,
          provider: PROVIDER,
          verifier: VERIFIER,
          nonce: "nonce",
          state: "state",
          redirectUri: REDIRECT_URI,
          section: SECTION,
        }),
      );
      window.history.replaceState(null, "", search);
      onTestFinished(() => {
        sessionStorage.clear();
        window.history.replaceState(null, "", "/");
      });
    };

    const renderReturn = async ({ address }: OIDCServer) => {
      let statuses: Status.NotificationSpec[] = [];
      const { wrapper, store } = await createStatusConsoleWrapper({
        client: createTestClient(address),
        status: connection.DEFAULT_STATUS,
        preloadedState: {
          [Session.Core.SLICE_NAME]: { ...CoreState(TYPED), selected: CORE_KEY },
        },
      });
      render(
        <>
          <CaptureStatuses onStatuses={(next) => (statuses = next)} />
          <SettingsSection />
          <ProviderAccounts />
          <Auth.Guard>
            <span>authenticated content</span>
          </Auth.Guard>
        </>,
        { wrapper },
      );
      return {
        store,
        statuses: () => statuses.map((s) => s.message),
        failed: () => statuses.find((s) => s.message === "Failed to link account"),
        unfinished: () => statuses.find((s) => s.message === "Link not finished"),
      };
    };

    it("should clear a saved login that is not valid without a status", async () => {
      const server = await serveOIDC();
      sessionStorage.setItem("synnax-oidc-login", JSON.stringify({ core: CORE_KEY }));
      onTestFinished(() => sessionStorage.clear());
      const { statuses } = await renderReturn(server);
      await screen.findByText("authenticated content");
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
      await expectAlways(() => expect(statuses()).toEqual([]));
    });

    it("should report a redirect for a saved login that is not valid", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?code=abc&state=state");
      sessionStorage.setItem("synnax-oidc-login", "{");
      const { statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Failed to log in"));
      expect(window.location.search).toBe("");
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
      expect(server.linked).toEqual([]);
    });

    it("should link the account and keep the session", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?code=abc&state=state");
      const { store, statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Linked account"));
      expect(server.linked).toEqual([
        {
          provider: PROVIDER,
          code: "abc",
          verifier: VERIFIER,
          nonce: "nonce",
          redirect_uri: REDIRECT_URI,
        },
      ]);
      const core = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      expect(core.oidc).toBeUndefined();
      expect(Session.Core.selectSelected(store.getState())?.key).toBe(CORE_KEY);
      expect(window.location.search).toBe("");
      expect(screen.getByText("authenticated content")).toBeTruthy();
      expect(screen.getByText(`Settings section: ${SECTION}`)).toBeTruthy();
      expect(await screen.findByText("Provider accounts: 1")).toBeTruthy();
    });

    it("should report a link the Core refuses", async () => {
      const server = await serveOIDC({ linkRefusal: "sy.validation" });
      returnFromProvider("/?code=abc&state=state");
      const { statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Failed to link account"));
      expect(statuses()).not.toContain("Linked account");
      expect(screen.getByText(`Settings section: ${SECTION}`)).toBeTruthy();
    });

    it("should name the provider when the user already has its account", async () => {
      const server = await serveOIDC({
        linkRefusal: ProviderLinkedError.TYPE,
      });
      returnFromProvider("/?code=abc&state=state");
      const { failed } = await renderReturn(server);
      await waitFor(() =>
        expect(failed()).toMatchObject({
          description: `You already have a ${PROVIDER} account linked.`,
        }),
      );
    });

    it("should report a cancelled link as not finished and keep the session", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?error=access_denied&state=state");
      const { store, statuses, unfinished } = await renderReturn(server);
      await waitFor(() =>
        expect(unfinished()).toMatchObject({
          variant: "info",
          description: "You cancelled the login, or the provider refused it.",
        }),
      );
      expect(statuses()).not.toContain("Failed to link account");
      expect(server.linked).toEqual([]);
      expect(Session.Core.selectSelected(store.getState())?.key).toBe(CORE_KEY);
      expect(screen.getByText("authenticated content")).toBeTruthy();
      expect(screen.getByText(`Settings section: ${SECTION}`)).toBeTruthy();
    });

    it("should give the provider's reason for a link it denied", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?error=access_denied&error_description=Denied&state=state");
      const { unfinished } = await renderReturn(server);
      await waitFor(() =>
        expect(unfinished()).toMatchObject({ variant: "info", description: "Denied." }),
      );
    });

    it("should report a provider error as a failed link", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?error=server_error&state=state");
      const { statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Failed to link account"));
      expect(server.linked).toEqual([]);
    });

    it("should refuse a link another user started", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?code=abc&state=state", CORE_KEY, "another-user");
      const { statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Failed to link account"));
      expect(server.linked).toEqual([]);
    });

    it("should refuse a link that another Core started", async () => {
      const server = await serveOIDC();
      returnFromProvider("/?code=abc&state=state", "another-core");
      const { statuses } = await renderReturn(server);
      await waitFor(() => expect(statuses()).toContain("Failed to link account"));
      expect(server.linked).toEqual([]);
    });
  });

  describe("a return from the provider with no code", () => {
    const UNFINISHED = /^You cancelled the login, or the provider refused it\./;

    const renderReturn = async (
      status: connection.Status,
      core = LOCAL,
      invite: Session.Link.Invite | null = null,
      { purpose = "login", error = "access_denied" } = {},
    ) => {
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose,
          core: CORE_KEY,
          provider: "company-sso",
          verifier: "verifier",
          nonce: "nonce",
          state: "state",
          redirectUri: "https://core.example.com/",
        }),
      );
      window.history.replaceState(null, "", `/?error=${error}&state=state`);
      onTestFinished(() => {
        sessionStorage.clear();
        window.history.replaceState(null, "", "/");
      });
      let statuses: Status.NotificationSpec[] = [];
      const { setStatus } = await renderWithStatus(
        <>
          <CaptureStatuses onStatuses={(next) => (statuses = next)} />
          <Auth.Guard>
            <span>authenticated content</span>
          </Auth.Guard>
        </>,
        {
          client: null,
          status,
          preloadedState: {
            [Session.Core.SLICE_NAME]: { ...CoreState(core), selected: CORE_KEY },
            [Session.Link.SLICE_NAME]: { ...Session.Link.ZERO_SLICE_STATE, invite },
          },
        },
      );
      return { setStatus, statuses: () => statuses };
    };

    const CONNECTED = { ...connection.DEFAULT_STATUS, variant: "success" as const };

    it("should clear the reason on the card once a session opens", async () => {
      const { setStatus } = await renderReturn(connection.DEFAULT_STATUS);
      expect(await screen.findByText(UNFINISHED)).toBeTruthy();
      act(() => setStatus(CONNECTED));
      act(() => setStatus(connection.DEFAULT_STATUS));
      expect(await screen.findByLabelText("Password")).toBeTruthy();
      expect(screen.queryByText(UNFINISHED)).toBeNull();
    });

    it("should keep the reason on the card of an invite over an open session", async () => {
      const { statuses } = await renderReturn(CONNECTED, TYPED, {
        core: CORE_KEY,
        code: "syi_code",
      });
      expect(await screen.findByText(UNFINISHED)).toBeTruthy();
      await expectAlways(() => {
        expect(screen.queryByText(UNFINISHED)).not.toBeNull();
        expect(statuses()).toEqual([]);
      });
    });

    it("should give the reason in a status over an open session", async () => {
      const { statuses } = await renderReturn(CONNECTED, TYPED);
      await waitFor(() =>
        expect(statuses()).toEqual([
          expect.objectContaining({
            variant: "info",
            message: "Login not finished",
            description: expect.stringMatching(UNFINISHED),
          }),
        ]),
      );
    });

    it.each([
      ["login", "Failed to log in"],
      ["invite", "Failed to redeem invite code"],
    ])(
      "should say over an open session that the %s failed",
      async (purpose, message) => {
        const { statuses } = await renderReturn(CONNECTED, TYPED, null, {
          purpose,
          error: "server_error",
        });
        await waitFor(() =>
          expect(statuses()).toEqual([
            expect.objectContaining({
              variant: "error",
              message,
              description: expect.stringContaining("server_error"),
            }),
          ]),
        );
      },
    );
  });

  describe("an invite's return", () => {
    const CODE = "syi_code";
    const REDEEM = "/auth/oidc/invite/redeem";

    const beginReturn = (): void => {
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose: "invite",
          invite: CODE,
          core: CORE_KEY,
          provider: "company-sso",
          verifier: "verifier",
          nonce: "nonce",
          state: "state",
          redirectUri: "https://core.example.com/",
        }),
      );
      window.history.replaceState(null, "", "/?code=abc&state=state");
      onTestFinished(() => {
        sessionStorage.clear();
        window.history.replaceState(null, "", "/");
      });
    };

    const renderReturn = async (server: OIDCServer) => {
      const core = { ...LOCAL, ...server.address };
      beginReturn();
      let statuses: Status.NotificationSpec[] = [];
      const { wrapper, store } = await createStatusConsoleWrapper({
        client: null,
        status: connection.DEFAULT_STATUS,
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [CORE_KEY]: core },
          },
        },
      });
      render(
        <>
          <CaptureStatuses onStatuses={(next) => (statuses = next)} />
          <Auth.Guard>
            <span>authenticated content</span>
          </Auth.Guard>
        </>,
        { wrapper },
      );
      return { core, store, statuses: () => statuses };
    };

    // On a page the Core serves, with the Core selected and the production params.
    const renderServedReturn = async (server: OIDCServer): Promise<Client[]> => {
      const { host, port } = server.address;
      pinLocationOrigin(`http://${host}:${port}`, "?code=abc&state=state");
      beginReturn();
      disableActEnvironment();
      const { wrapper: Console } = await createConsoleWrapper({
        client: null,
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [CORE_KEY]: { ...LOCAL, ...server.address } },
            selected: CORE_KEY,
          },
        },
      });
      const ConnParamsProvider = ({ children }: PropsWithChildren): ReactElement => {
        const connParams = PlatformCore.useConnParams();
        return <Synnax.Provider connParams={connParams}>{children}</Synnax.Provider>;
      };
      const clients: Client[] = [];
      const RecordClient = (): null => {
        const client = Synnax.use();
        if (client != null && clients.at(-1) !== client) clients.push(client);
        return null;
      };
      render(
        <Console>
          <ConnParamsProvider>
            <Auth.Guard>
              <RecordClient />
            </Auth.Guard>
          </ConnParamsProvider>
        </Console>,
      );
      return clients;
    };

    it("should redeem the code instead of logging in or linking", async () => {
      const server = await serveOIDC();
      const { store } = await renderReturn(server);
      await waitFor(() =>
        expect(Session.Core.selectSelected(store.getState())?.key).toBe(CORE_KEY),
      );
      expect(server.redeemed).toEqual([
        expect.objectContaining({
          token: CODE,
          cookie: false,
          credentials: expect.objectContaining({ code: "abc" }),
        }),
      ]);
      expect(server.sessionsCreated).toBe(0);
      expect(server.linked).toEqual([]);
      const record = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      expect(record.oidc).toBeUndefined();
      expect(record.token).toBe("sys_invited");
      expect(window.location.search).toBe("");
    });

    it("should leave the session to a cookie on a page the Core serves", async () => {
      const server = await serveOIDC();
      pinLocationOrigin(
        `http://${server.address.host}:${server.address.port}`,
        "?code=abc&state=state",
      );
      const { store } = await renderReturn(server);
      await waitFor(() =>
        expect(Session.Core.selectSelected(store.getState())?.key).toBe(CORE_KEY),
      );
      expect(server.redeemed[0].cookie).toBe(true);
      const record = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      expect(record.token).toBeUndefined();
    });

    it("should replace a client that rejected the expired cookie", async () => {
      const hold = createHold(REDEEM);
      const clients = await renderServedReturn(
        await serveOIDC({ cookieExpired: true, hold }),
      );
      await waitFor(() =>
        expect(clients[0]?.connection.status.details.error).toBeInstanceOf(Error),
      );
      hold.release();
      await waitFor(() => expect(clients).toHaveLength(2));
      await waitFor(() => expect(clients[1].auth.authenticated).toBe(true));
    });

    // The previous user's cache and change stream must not reach the invited user.
    it("should replace a client that another tab's cookie connected", async () => {
      const hold = createHold(REDEEM);
      const clients = await renderServedReturn(await serveOIDC({ hold }));
      await waitFor(() => expect(clients[0]?.auth.authenticated).toBe(true));
      hold.release();
      await waitFor(() => expect(clients).toHaveLength(2));
    });

    it("should keep an edit made while the code redeems", async () => {
      const hold = createHold(REDEEM);
      const { core, store } = await renderReturn(await serveOIDC({ hold }));
      act(() => {
        store.dispatch(Session.Core.set({ ...core, name: "Renamed" }));
      });
      hold.release();
      await waitFor(() =>
        expect(Session.Core.selectSelected(store.getState())?.key).toBe(CORE_KEY),
      );
      const record = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      expect(record.name).toBe("Renamed");
      expect(record.token).toBe("sys_invited");
    });

    it.each([
      ["is removed", (core: Session.Core.Core) => Session.Core.remove(core.key)],
      [
        "moves",
        (core: Session.Core.Core) => Session.Core.set({ ...core, port: core.port + 1 }),
      ],
    ])("should stop when the Core %s while the code redeems", async (_, change) => {
      const hold = createHold(REDEEM);
      const { core, store, statuses } = await renderReturn(await serveOIDC({ hold }));
      act(() => {
        store.dispatch(change(core));
      });
      const changed = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      hold.release();
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            message: "Failed to redeem invite code",
            description: expect.stringContaining("Log in again."),
          }),
        ),
      );
      const { cores } = store.getState()[Session.Core.SLICE_NAME];
      expect(cores[CORE_KEY]).toEqual(changed);
      expect(store.getState().core.selected).toBeUndefined();
    });

    it("should say on the card that the provider refused the login", async () => {
      const server = await serveOIDC({ loginRefusal: ProviderRefusedError.TYPE });
      const { host, port } = server.address;
      pinLocationOrigin(`http://${host}:${port}`, "?code=abc&state=state");
      const { store } = await renderReturn(server);
      expect(await screen.findByText(/^The provider refused the login\./)).toBeTruthy();
      expect(Session.Core.selectSelectedKey(store.getState())).toBeUndefined();
    });

    it("should explain a refused code and open no session", async () => {
      const server = await serveOIDC({ inviteRefused: true });
      const { store, statuses } = await renderReturn(server);
      await waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            message: "Failed to redeem invite code",
            description: expect.stringMatching(
              /^This invite code is not valid\. Ask your administrator for a new one\.: /,
            ),
          }),
        ),
      );
      expect(store.getState().core.selected).toBeUndefined();
      const record = store.getState()[Session.Core.SLICE_NAME].cores[CORE_KEY];
      expect(record.token).toBeUndefined();
    });
  });

  it.each([
    ["shows the session without an invite", null, true],
    ["shows the login surface over the session for an invite", "syi_code", false],
  ])("should %s", async (_, code, sessionShown) => {
    // a Core with a password has a login, so only the invite can hide the session
    const loggedIn = { ...LOCAL, ...TEST_CREDENTIALS };
    await renderWithConsole(
      <Auth.Guard>
        <span>authenticated content</span>
      </Auth.Guard>,
      {
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [CORE_KEY]: loggedIn },
            selected: CORE_KEY,
          },
          [Session.Link.SLICE_NAME]: {
            ...Session.Link.ZERO_SLICE_STATE,
            invite: code == null ? null : { core: CORE_KEY, code },
          },
        },
      },
    );
    if (sessionShown)
      expect(await screen.findByText("authenticated content")).toBeTruthy();
    else {
      expect(await screen.findByLabelText("Invite code")).toBeTruthy();
      expect(screen.queryByText("authenticated content")).toBeNull();
    }
  });

  it("should render the login screen when no Core is selected", async () => {
    await renderGuard();
    expect(screen.getAllByText("Log in").length).toBeGreaterThan(0);
    expect(screen.queryByText("authenticated content")).toBeNull();
  });

  it("should select the Core after a successful login", async () => {
    pinLocationOrigin(`http://${CONNECTION_PARAMS.host}:${CONNECTION_PARAMS.port}`);
    const store = await renderGuard();
    submitCredentials(TEST_CREDENTIALS.username, TEST_CREDENTIALS.password);
    // A session sees one served Core, so every login lands on that one entry rather
    // than minting another.
    await waitFor(() =>
      expect(Session.Core.selectSelected(store.getState())?.key).toBe(
        Session.Core.SERVED_KEY,
      ),
    );
    expect(await screen.findByText("authenticated content")).toBeTruthy();
    const state = store.getState();
    const key = Session.Core.selectSelected(state)?.key;
    if (key == null) throw new Error("no Core selected");
    const core = Session.Core.selectState(state, key);
    expect(core?.username).toBe("synnax");
  });

  it("should return to the login surface when credentials are rejected", async () => {
    pinLocationOrigin(`http://${CONNECTION_PARAMS.host}:${CONNECTION_PARAMS.port}`);
    const { wrapper, store } = await createSessionConsoleWrapper({ client: null });
    render(
      <Session.SettledProvider>
        <Auth.Guard>
          <Auth.ConnectionGuard>
            <Core.Badge />
            <span>authenticated content</span>
          </Auth.ConnectionGuard>
        </Auth.Guard>
      </Session.SettledProvider>,
      { wrapper },
    );
    submitCredentials("synnax", uniqueName("wrong"));
    await waitFor(() =>
      expect(Session.Core.selectSelected(store.getState())?.key).toBeDefined(),
    );
    const key = Session.Core.selectSelected(store.getState())?.key;
    expect(await screen.findByText("Incorrect username or password.")).toBeTruthy();
    expect(screen.getAllByText("Log in").length).toBeGreaterThan(0);
    expect(screen.queryByText("authenticated content")).toBeNull();
    submitCredentials(TEST_CREDENTIALS.username, TEST_CREDENTIALS.password);
    await waitFor(
      () => expect(document.querySelector(".lyra--status-success")).toBeTruthy(),
      { timeout: 10000 },
    );
    // The login sequence swaps the Core and project partitions in turn; the workspace
    // settles once the second swap hydrates.
    expect(
      await screen.findByText("authenticated content", {}, { timeout: 10000 }),
    ).toBeTruthy();
    expect(screen.queryByText("Incorrect username or password.")).toBeNull();
    // A retry after a rejected login reuses the served entry rather than minting a
    // duplicate.
    const selected = Session.Core.selectSelected(store.getState())?.key;
    expect(selected).toBe(key);
    const added = Object.values(store.getState()[Session.Core.SLICE_NAME].cores)
      .map(({ key: k }) => k)
      .filter((k) => k !== "LOCAL");
    expect(added).toEqual([selected]);
  });

  it("should surface connection trouble at a cold start against an unreachable Core", async () => {
    await renderUnreachable();
    expect(await screen.findByText("Retry now", {}, { timeout: 10000 })).toBeTruthy();
    expect(screen.getAllByText("localhost:9098").length).toBeGreaterThan(0);
    expect(screen.queryByText("Preparing your workspace...")).toBeNull();
    expect(screen.queryByText("authenticated content")).toBeNull();
  });

  it("should give why the CNSA 2.0 proxy did not start for a cnsa2 Core", async () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    onTestFinished(() => {
      mocks.tlsProxyError = undefined;
    });
    await renderUnreachable({ insecure: false, cnsa2: true });
    expect(
      await screen.findByText("CNSA 2.0 proxy not running", {}, { timeout: 10000 }),
    ).toBeTruthy();
    expectProxyReason(document.body);
  });

  describe("a desktop Console and a certificate", () => {
    const CA = "a1".repeat(32);
    const answer = (certificate: Trust.Certificate): void => {
      mocks.engine = "tauri";
      onTestFinished(() => {
        mocks.engine = "web";
        clearMocks();
      });
      mockWindows("main");
      mockIPC((cmd) => (cmd === "core_certificate" ? certificate : null));
    };

    it("should say that the certificate of the Core changed", async () => {
      answer({ state: "changed" });
      await renderUnreachable({ insecure: false, ca: CA });
      expect(
        await screen.findByText(
          "The certificate of the Core changed",
          {},
          { timeout: 10000 },
        ),
      ).toBeTruthy();
      expect(screen.queryByText("The codes match")).toBeNull();
    });

    it("should let a person compare the code of a Core they forgot", async () => {
      answer({ state: "unknown", ca: CA });
      await renderUnreachable({ insecure: false });
      expect(
        await screen.findByText("The codes match", {}, { timeout: 10000 }),
      ).toBeTruthy();
      expect(screen.getByText(installation.certificateCode(CA))).toBeTruthy();
    });
  });

  it("should not offer to edit the connection in a browser", async () => {
    await renderUnreachable();
    await screen.findByText("Retry now", {}, { timeout: 10000 });
    expect(screen.queryByText("Edit connection")).toBeNull();
  });

  it("should offer to edit the connection on the dev server", async () => {
    mocks.coreSelectable = true;
    await renderUnreachable();
    expect(
      await screen.findByText("Edit connection", {}, { timeout: 10000 }),
    ).toBeTruthy();
  });

  it("should offer to edit the connection on desktop", async () => {
    mocks.engine = "tauri";
    mockWindows("main");
    // A dev build version skips the update check.
    mockIPC((cmd) => (cmd === "plugin:app|version" ? "0.0.0" : undefined));
    onTestFinished(clearMocks);
    await renderUnreachable();
    expect(
      await screen.findByText("Edit connection", {}, { timeout: 10000 }),
    ).toBeTruthy();
  });

  it("should disable the retry button while a check is in flight", async () => {
    await renderUnreachable();
    await screen.findByText("Retry now", {}, { timeout: 10000 });
    // The scheduled retries raise the same flag, so the assertion starts from a
    // gap between them rather than from whatever the countdown happens to be doing.
    await waitFor(
      () => expect(findButton("Retry now").getAttribute("aria-disabled")).toBeNull(),
      { timeout: 10000 },
    );
    fireEvent.click(findButton("Retry now"));
    await waitFor(() =>
      expect(findButton("Retry now").getAttribute("aria-disabled")).toBe("true"),
    );
  });
});

describe("connection guard permissions", () => {
  const createGuardWrapper = async (): Promise<FC<PropsWithChildren>> => {
    const { wrapper: SessionWrapper } = await createSessionConsoleWrapper({
      client: null,
      // The connection guard needs credentials, which LOCAL deliberately lacks.
      preloadedState: createCoreState(
        [createCore("Local", { key: CORE_KEY })],
        CORE_KEY,
      ),
    });
    const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <SessionWrapper>
        <Session.SettledProvider>
          <Auth.Guard>
            <Auth.ConnectionGuard>{children}</Auth.ConnectionGuard>
          </Auth.Guard>
        </Session.SettledProvider>
      </SessionWrapper>
    );
    Wrapper.displayName = "GuardWrapper";
    return Wrapper;
  };

  it("should never render a guarded child against an empty policy set", async () => {
    const wrapper = await createGuardWrapper();
    const verdicts: boolean[] = [];
    const { result } = renderHook(
      () => {
        const client = Synnax.use();
        const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
        if (client != null) verdicts.push(granted);
        return granted;
      },
      { wrapper },
    );
    await waitFor(() => expect(result.current).toBe(true), { timeout: 10000 });
    expect(verdicts).not.toContain(false);
  });

  it("should hold the splash while the policies load", async () => {
    const wrapper = await createGuardWrapper();
    render(<span>authenticated content</span>, { wrapper });
    expect(screen.queryByText("authenticated content")).toBeNull();
    expect(
      await screen.findByText("authenticated content", {}, { timeout: 10000 }),
    ).toBeTruthy();
  });

  it("should return to the login surface through Log out", async () => {
    const { proxy, client } = await createProxiedTestClient({
      retry: FAST_RETRY,
      onRetry: () => {},
    });
    const { wrapper } = await createConsoleWrapper({
      client,
      preloadedState: {
        [Session.Core.SLICE_NAME]: { ...CoreState(TYPED), selected: CORE_KEY },
      },
      skipPermissionLoad: true,
    });
    // A Core that stays unreachable fails the permissions load.
    await proxy.sever();
    await renderSuspended(
      <Auth.Guard>
        <Auth.ConnectionGuard>
          <span>authenticated content</span>
        </Auth.ConnectionGuard>
      </Auth.Guard>,
      { wrapper, onCaughtError: () => {} },
    );
    expect(await screen.findByRole("button", { name: "Retry" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Log out" }));
    await waitFor(() =>
      expect(screen.getAllByText("Log in").length).toBeGreaterThan(0),
    );
    expect(screen.queryByText("authenticated content")).toBeNull();
  });

  const PASSWORD = "synnax-password";

  const createUserWithRole = async (
    client: ReturnType<typeof createTestClient>,
    roleName: string,
  ): Promise<string> => {
    const roles = await client.access.roles.retrieve({});
    const role = roles.find(({ name }) => name === roleName);
    if (role == null) throw new Error(`${roleName} role not provisioned`);
    const { username } = await createTestUser(client, {
      role: role.key,
      username: uniqueName("role_user"),
      password: PASSWORD,
    });
    return username;
  };

  const renderGuardedContent = async (): Promise<void> => {
    pinLocationOrigin(`http://${CONNECTION_PARAMS.host}:${CONNECTION_PARAMS.port}`);
    const { wrapper } = await createSessionConsoleWrapper({ client: null });
    render(
      <Session.SettledProvider>
        <Auth.Guard>
          <Auth.ConnectionGuard>
            <span>authenticated content</span>
          </Auth.ConnectionGuard>
        </Auth.Guard>
      </Session.SettledProvider>,
      { wrapper },
    );
  };

  it.each(["Owner", "Engineer", "Operator", "Viewer", "Driver"])(
    "should render the workspace for the %s role",
    async (roleName) => {
      const client = createTestClient();
      const username = await createUserWithRole(client, roleName);
      await renderGuardedContent();
      submitCredentials(username, PASSWORD);
      expect(
        await screen.findByText("authenticated content", {}, { timeout: 10000 }),
      ).toBeTruthy();
    },
  );
});
