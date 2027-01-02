// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createServer } from "node:http";
import type { AddressInfo } from "node:net";

import {
  AccountUnlinkedError,
  auth,
  AuthError,
  connection,
  ExpiredTokenError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  PasswordChangedError,
  ProviderRefusedError,
  SessionEndedError,
  SessionRevokedError,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { expectAlways } from "@synnaxlabs/x/testutil";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { fireEvent, render, screen } from "@testing-library/react";
import {
  afterEach,
  assert,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import type { Runtime } from "@/session/runtime";

// A serving Core skips the Core step, and detection reports one for every browser
// build. The module is the only seam. A spec may still serve the page from the Core,
// which keeps a redeemed session in a cookie.
const page = vi.hoisted((): { served: boolean; serving: Session.Core.Core | null } => ({
  served: false,
  serving: null,
}));

vi.mock("@/platform/core/detectConnection", () => ({
  detectConnection: () => page.serving,
  servesPage: () => page.served,
}));

const runtime = vi.hoisted(
  (): { engine: "web" | "tauri"; tlsProxyError?: Runtime.TLSProxyError } => ({
    engine: "web",
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, runtime);
});

import { Auth } from "@/feature/auth";
import {
  createHold,
  serveOIDC,
  type ServeOIDCParams,
} from "@/platform/core/server/testutil";
import { OIDC_SECRETS } from "@/platform/core/testutil";
import { findButton } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  createSessionConsoleWrapper,
  createStatusConsoleWrapper,
  disableActEnvironment,
  expectProxyReason,
  getBySelector,
  renderWithStatus,
  TLS_PROXY_ERROR,
} from "@/testutil";

const client = createTestClient();

// Dead ports: the list checks each Core, and no assertion here reads the result.
const ALPHA = createCore("alpha", { name: "Alpha", port: 9098, username: "ada" });
const BETA = createCore("beta", { name: "Beta", port: 9099, username: "grace" });

const TWO_CORES = {
  [Session.Core.SLICE_NAME]: {
    ...Session.Core.ZERO_SLICE_STATE,
    cores: { [ALPHA.key]: ALPHA, [BETA.key]: BETA },
    order: [ALPHA.key, BETA.key],
    selected: ALPHA.key,
  },
};

const GUARDED = (
  <Auth.ConnectionGuard>
    <span>workspace</span>
  </Auth.ConnectionGuard>
);

// No test Core turns passwords off or accepts a provider, so a local server answers the
// methods request. The Console asks once for the methods and again for the providers;
// null providers fail that second request, and null methods fail both, as a Core older
// than the methods endpoint does. A token opens a session for any code, and without one
// the server rejects every code. A held promise delays the answer to the providers
// request until it resolves. A function gives the providers or the hold of each
// request.
const serveAuth = async (
  methods: string[] | null,
  providersOf: auth.OIDCLogin[] | null | (() => auth.OIDCLogin[] | null) = [],
  onServed?: () => void,
  token?: string,
  held?: Promise<void> | (() => Promise<void>),
): Promise<Session.Core.Core> => {
  // the local auth server answers outside any act
  disableActEnvironment();
  let methodsRequests = 0;
  const server = createServer((req, res) => {
    req.resume();
    req.on("end", () => {
      if (token != null && req.url?.endsWith("/auth/session/create") === true) {
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ token, session: SESSION }));
        return;
      }
      const isMethods = req.url?.endsWith("/auth/methods") === true;
      if (isMethods) methodsRequests += 1;
      const providersRequest = isMethods && methodsRequests > 1;
      const answer = (): void => {
        const providers =
          typeof providersOf === "function" ? providersOf() : providersOf;
        if (methods == null || !isMethods || (providers == null && providersRequest)) {
          res.statusCode = 404;
          res.end(onServed);
          return;
        }
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ methods, providers: providers ?? [] }), onServed);
      };
      if (providersRequest && held != null)
        void (typeof held === "function" ? held() : held).then(answer);
      else answer();
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  onTestFinished(
    async () => await new Promise<void>((resolve) => server.close(() => resolve())),
  );
  return { ...ALPHA, host: "127.0.0.1", port: (server.address() as AddressInfo).port };
};

const SESSION = {
  key: "8b7c3e52-6f0a-4c1d-9e2b-3a4f5d6e7f80",
  subject: { type: "user", key: "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f" },
  credential: "2d3e4f5a-6b7c-4d8e-9f0a-1b2c3d4e5f60",
  lastActive: 0,
};

const PROVIDER: auth.OIDCLogin = {
  provider: "company-sso",
  issuer: "https://sso.example.com",
  authorizationEndpoint: "https://sso.example.com/authorize",
  clientId: "synnax",
};

const rejected = (error: Error): connection.Status => ({
  ...connection.DEFAULT_STATUS,
  variant: "error",
  name: ALPHA.name,
  message: "Failed to authenticate",
  description: error.message,
  details: { ...connection.DEFAULT_STATUS.details, reason: "auth", error },
});

const INVITE_CONTROL = "I have an invite code";
const PROVIDERS_FAILED_HEADING = "Failed to retrieve the login providers";
const TRY_AGAIN = "Try again";
const INVITE_LABEL = "Invite code";
const INVITE_CODE = "syi_code";

// a server that also answers invites, and the record of a Core that reaches it
const serveInvites = async (params?: ServeOIDCParams) => {
  // the local auth server answers outside any act
  disableActEnvironment();
  const server = await serveOIDC({
    methods: ["oidc"],
    providers: [PROVIDER],
    ...params,
  });
  return { server, core: { ...ALPHA, ...server.address } };
};

const typeInviteCode = async (): Promise<void> => {
  fireEvent.click(await screen.findByText(ALPHA.name));
  fireEvent.click(await screen.findByText(INVITE_CONTROL));
  // a space comes along with a pasted code
  fireEvent.change(await screen.findByLabelText(INVITE_LABEL), {
    target: { value: ` ${INVITE_CODE}\n` },
  });
};

const enterInviteCode = async (): Promise<void> => {
  await typeInviteCode();
  fireEvent.click(await screen.findByText("Log in with company-sso"));
};

const PROVIDER_REFUSED =
  "The provider refused the login. Log in again. If it fails again, ask your " +
  "administrator to read the cause in the log of the Core.";
const ACCOUNT_UNLINKED =
  "No user is linked to this account. Ask your administrator for an invite code.";
const UNFINISHED = "You cancelled the login, or the provider refused it. Log in again.";

const expectNotice = async (message: string, variant = "error"): Promise<void> => {
  const note = (await screen.findByText(message)).closest(ERROR);
  expect(note?.classList).toContain(`lyra--${variant}`);
};

const BACK = ".console-login__back";
const ERROR = ".console-login__error";
const GHOST = "console--ghost";
const USERNAME_LABEL = "Username";

// The desktop specs leave out the session's client: it connects through the keychain,
// which the session wrapper bypasses.
const renderLogin = async (
  alpha = ALPHA,
  createWrapper = createSessionConsoleWrapper,
  beta = BETA,
  invite: Session.Link.Invite | null = null,
) => {
  let statuses: Status.NotificationSpec[] = [];
  const { wrapper, store } = await createWrapper({
    client: null,
    preloadedState: {
      [Session.Core.SLICE_NAME]: {
        ...Session.Core.ZERO_SLICE_STATE,
        cores: { [alpha.key]: alpha, [beta.key]: beta },
        order: [alpha.key, beta.key],
        selected: undefined,
      },
      [Session.Link.SLICE_NAME]: { ...Session.Link.ZERO_SLICE_STATE, invite },
    },
  });
  const { container } = render(
    <>
      <CaptureStatuses onStatuses={(next) => (statuses = next)} />
      <Auth.Guard>
        <span>workspace</span>
      </Auth.Guard>
    </>,
    { wrapper },
  );
  return { container, store, statuses: () => statuses };
};

// The desktop shell of a dev build: its main window, keychain, loopback listener, and
// the browser a login hands the provider page to. The browser returns at once with the
// state the Console waits for, after the given redirect query.
const fakeDesktop = (
  onWait?: () => void,
  query = "code=abc",
  keychainFails = false,
) => {
  const ipc = { listens: 0, saved: new Map<string, string>() };
  mockWindows("main");
  mockIPC((cmd, args) => {
    const { account, secret, state } = args as Record<string, string>;
    switch (cmd) {
      case "plugin:app|version":
        return "0.0.0";
      case "keychain_set":
        if (keychainFails) throw new Error("no secret service");
        ipc.saved.set(account, secret);
        return undefined;
      case "oidc_secrets":
        return OIDC_SECRETS;
      case "oidc_listen":
        ipc.listens += 1;
        return 4242;
      case "oidc_wait":
        onWait?.();
        return `${query}&state=${state}`;
      default:
        return undefined;
    }
  });
  onTestFinished(clearMocks);
  return ipc;
};

const expectNotFinished = async (
  statuses: () => Status.NotificationSpec[],
  description: string,
): Promise<void> => {
  await vi.waitFor(() =>
    expect(statuses()).toContainEqual(
      expect.objectContaining({
        variant: "info",
        message: "Login not finished",
        description,
      }),
    ),
  );
  expect(statuses().map((s) => s.variant)).not.toContain("error");
};

describe("Auth login", () => {
  // jsdom serves no secure context; provider login needs one
  const setSecureContext = (secure: boolean) =>
    Object.defineProperty(window, "isSecureContext", {
      value: secure,
      configurable: true,
    });

  beforeEach(() => setSecureContext(true));

  afterEach(() => setSecureContext(false));

  it("should start on the Core list when no Core is selected", async () => {
    await renderLogin();
    expect(await screen.findByText(ALPHA.name)).toBeTruthy();
    expect(screen.getByText(BETA.name)).toBeTruthy();
    expect(screen.queryByLabelText(USERNAME_LABEL)).toBeNull();
  });

  it("should advance to the credentials with the Core's saved username", async () => {
    await renderLogin();
    fireEvent.click(await screen.findByText(BETA.name));
    const username = await screen.findByLabelText(USERNAME_LABEL);
    assert(username instanceof HTMLInputElement);
    expect(username.value).toBe(BETA.username);
    expect(screen.queryByText(ALPHA.name)).toBeNull();
  });

  it("should let a password manager fill the login form", async () => {
    await renderLogin();
    fireEvent.click(await screen.findByText(ALPHA.name));
    const username = await screen.findByLabelText<HTMLInputElement>(USERNAME_LABEL);
    const password = screen.getByLabelText<HTMLInputElement>("Password");
    expect([username.name, username.autocomplete]).toEqual(["username", "username"]);
    expect([password.name, password.autocomplete]).toEqual([
      "password",
      "current-password",
    ]);
    expect(username.form).not.toBeNull();
    expect(password.form).toBe(username.form);
  });

  it("should name the Core and its address above the credentials", async () => {
    await renderLogin();
    fireEvent.click(await screen.findByText(BETA.name));
    await screen.findByLabelText(USERNAME_LABEL);
    expect(screen.getByText(BETA.name)).toBeTruthy();
    expect(screen.getByText(`${BETA.host}:${BETA.port}`)).toBeTruthy();
  });

  it.each([
    ["a remote Core without TLS", { host: "core.invalid", insecure: true }, true],
    ["a remote Core with TLS", { host: "core.invalid", insecure: false }, false],
    ["a loopback address without TLS", { host: "127.0.0.1", insecure: true }, false],
  ])("should decide on a plain text warning for %s", async (_, address, warned) => {
    await renderLogin(ALPHA, undefined, { ...BETA, ...address });
    fireEvent.click(await screen.findByText(BETA.name));
    await screen.findByLabelText(USERNAME_LABEL);
    const warning = screen.queryByText(/others on the network can read your password/);
    expect(warning != null).toBe(warned);
  });

  // 0.0.0.0 reaches the local server but is not a loopback address.
  it("should not warn about plain text when the Core accepts no passwords", async () => {
    disableActEnvironment();
    const { address } = await serveOIDC({ methods: ["oidc"], providers: [PROVIDER] });
    await renderLogin(ALPHA, undefined, { ...BETA, ...address, host: "0.0.0.0" });
    fireEvent.click(await screen.findByText(BETA.name));
    await screen.findByText("Log in with company-sso");
    expect(screen.queryByText(/others on the network can read/)).toBeNull();
  });

  it("should keep the password form when the Core accepts passwords", async () => {
    let served!: () => void;
    const answered = new Promise<void>((resolve) => (served = resolve));
    await renderLogin(await serveAuth(["password", "api_key"], [], () => served()));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await answered;
    await expectAlways(() => {
      expect(screen.queryByLabelText(USERNAME_LABEL)).not.toBeNull();
      expect(screen.queryByText("No way to log in")).toBeNull();
    });
  });

  it("should hide the password form when the Core refuses passwords", async () => {
    await renderLogin(await serveAuth(["api_key"]));
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText("No way to log in")).toBeTruthy();
    expect(screen.queryByLabelText(USERNAME_LABEL)).toBeNull();
  });

  it("should keep the password form when the Core has no methods endpoint", async () => {
    let served!: () => void;
    const answered = new Promise<void>((resolve) => (served = resolve));
    await renderLogin(await serveAuth(null, [], () => served()));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await answered;
    await expectAlways(() => {
      expect(screen.queryByLabelText(USERNAME_LABEL)).not.toBeNull();
      expect(screen.queryByText("No way to log in")).toBeNull();
    });
  });

  it("should drop the methods the client does not know", async () => {
    const { port } = await serveAuth(["api_key", "carrier_pigeon"]);
    const client = auth.createTokenlessClient({
      host: "127.0.0.1",
      port,
      insecure: true,
    });
    expect(await auth.retrieveMethods(client)).toEqual(["api_key"]);
  });

  it("should offer each provider the Core accepts", async () => {
    const core = await serveAuth(
      ["password", "oidc"],
      [
        {
          provider: "company-sso",
          issuer: "https://sso.example.com",
          authorizationEndpoint: "https://sso.example.com/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText("Log in with company-sso")).toBeTruthy();
    expect(screen.getByLabelText(USERNAME_LABEL)).toBeTruthy();
    expect(screen.getByText("or")).toBeTruthy();
  });

  it("should show only providers when the Core refuses passwords", async () => {
    const core = await serveAuth(
      ["oidc"],
      [
        {
          provider: "company-sso",
          issuer: "https://sso.example.com",
          authorizationEndpoint: "https://sso.example.com/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText("Log in with company-sso")).toBeTruthy();
    expect(screen.queryByText("No way to log in")).toBeNull();
    expect(screen.queryByLabelText(USERNAME_LABEL)).toBeNull();
    expect(screen.queryByText("or")).toBeNull();
  });

  it("should name and mark the providers of known brands", async () => {
    const core = await serveAuth(
      ["oidc"],
      [
        {
          provider: "google",
          issuer: "https://accounts.google.com",
          authorizationEndpoint: "https://accounts.google.com/o/oauth2/v2/auth",
          clientId: "synnax",
        },
        {
          provider: "corp-sso",
          issuer: "https://acme.okta.com",
          authorizationEndpoint: "https://acme.okta.com/oauth2/v1/authorize",
          clientId: "synnax",
        },
        {
          provider: "azure-ad",
          issuer: "https://login.microsoftonline.com",
          authorizationEndpoint: "https://login.microsoftonline.com/acme/authorize",
          clientId: "synnax",
        },
        {
          provider: "plant-sso",
          issuer: "https://sso.plant.example.com",
          authorizationEndpoint: "https://sso.plant.example.com/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    const google = await screen.findByRole("button", { name: "Log in with Google" });
    const corp = screen.getByRole("button", { name: "Log in with corp-sso" });
    const microsoft = screen.getByRole("button", { name: "Log in with Microsoft" });
    const plant = screen.getByRole("button", { name: "Log in with plant-sso" });
    for (const button of [google, corp, microsoft, plant])
      expect(button.querySelector("svg")).not.toBeNull();
  });

  it("should draw the provider logos in brand color", async () => {
    const core = await serveAuth(
      ["oidc"],
      [
        {
          provider: "gitlab",
          issuer: "https://gitlab.com",
          authorizationEndpoint: "https://gitlab.com/oauth/authorize",
          clientId: "synnax",
        },
        {
          provider: "microsoft",
          issuer: "https://login.microsoftonline.com",
          authorizationEndpoint: "https://login.microsoftonline.com/acme/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    const gitlab = await screen.findByRole("button", { name: "Log in with GitLab" });
    const microsoft = screen.getByRole("button", { name: "Log in with Microsoft" });
    expect(gitlab.querySelector("svg")?.style.color).toEqual("rgb(226, 67, 41)");
    const parts = Array.from(microsoft.querySelectorAll<SVGGElement>("svg g"));
    expect(parts.map((part) => part.style.color)).toEqual([
      "rgb(242, 80, 34)",
      "rgb(127, 186, 0)",
      "rgb(0, 164, 239)",
      "rgb(255, 185, 0)",
    ]);
  });

  it("should explain that provider login needs HTTPS", async () => {
    setSecureContext(false);
    const core = await serveAuth(
      ["oidc"],
      [
        {
          provider: "company-sso",
          issuer: "https://sso.example.com",
          authorizationEndpoint: "https://sso.example.com/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText("Provider login needs HTTPS")).toBeTruthy();
    expect(screen.queryByText("Log in with company-sso")).toBeNull();
  });

  it("should say there is no way to log in without providers", async () => {
    await renderLogin(await serveAuth(["oidc"], []));
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText("No way to log in")).toBeTruthy();
  });

  it("should show a failed providers request in place of the form", async () => {
    const { statuses } = await renderLogin(await serveAuth(["oidc"], null));
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText(PROVIDERS_FAILED_HEADING)).toBeTruthy();
    const reason = screen.getByText(/HTTP 404 from .*\/auth\/methods/);
    expect(reason.closest(ERROR)).toBeNull();
    expect(getBySelector(document.body, ERROR).classList).toContain(GHOST);
    expect(screen.getByRole("button", { name: TRY_AGAIN })).toBeTruthy();
    expect(screen.queryByText("No way to log in")).toBeNull();
    expect(statuses()).toEqual([]);
  });

  it("should show the providers once a retry reaches a recovered Core", async () => {
    let providers: auth.OIDCLogin[] | null = null;
    await renderLogin(await serveAuth(["oidc"], () => providers));
    fireEvent.click(await screen.findByText(ALPHA.name));
    const retry = await screen.findByRole("button", { name: TRY_AGAIN });
    providers = [PROVIDER];
    fireEvent.click(retry);
    expect(await screen.findByText(`Log in with ${PROVIDER.provider}`)).toBeTruthy();
    expect(screen.queryByText(PROVIDERS_FAILED_HEADING)).toBeNull();
    expect(screen.queryByRole("button", { name: TRY_AGAIN })).toBeNull();
  });

  it("should focus the first provider once a retry succeeds", async () => {
    let providers: auth.OIDCLogin[] | null = null;
    await renderLogin(await serveAuth(["oidc"], () => providers));
    fireEvent.click(await screen.findByText(ALPHA.name));
    const retry = await screen.findByRole("button", { name: TRY_AGAIN });
    providers = [PROVIDER];
    retry.focus();
    fireEvent.click(retry);
    const login = await screen.findByRole("button", {
      name: `Log in with ${PROVIDER.provider}`,
    });
    await vi.waitFor(() => expect(document.activeElement).toBe(login));
  });

  it("should focus the username once a retry succeeds on a password card", async () => {
    let providers: auth.OIDCLogin[] | null = null;
    await renderLogin(await serveAuth(["password", "oidc"], () => providers));
    fireEvent.click(await screen.findByText(ALPHA.name));
    const retry = await screen.findByRole("button", { name: TRY_AGAIN });
    providers = [PROVIDER];
    retry.focus();
    fireEvent.click(retry);
    await screen.findByText(`Log in with ${PROVIDER.provider}`);
    await vi.waitFor(() =>
      expect(document.activeElement).toBe(screen.getByLabelText(USERNAME_LABEL)),
    );
  });

  it("should keep focus that moved while a retry ran", async () => {
    let providers: auth.OIDCLogin[] | null = null;
    let release = (): void => {};
    let gate = Promise.resolve();
    await renderLogin(
      await serveAuth(
        ["password", "oidc"],
        () => providers,
        undefined,
        undefined,
        () => gate,
      ),
    );
    fireEvent.click(await screen.findByText(ALPHA.name));
    const retry = await screen.findByRole("button", { name: TRY_AGAIN });
    providers = [PROVIDER];
    gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    retry.focus();
    fireEvent.click(retry);
    await vi.waitFor(() => expect(retry.getAttribute("aria-disabled")).toBe("true"));
    const password = getBySelector<HTMLInputElement>(
      document.body,
      "input[type='password']",
    );
    password.focus();
    release();
    await screen.findByText(`Log in with ${PROVIDER.provider}`);
    await expectAlways(() => expect(document.activeElement).toBe(password));
  });

  it("should show a failed providers request under the password form", async () => {
    await renderLogin(await serveAuth(["password", "oidc"], null));
    fireEvent.click(await screen.findByText(ALPHA.name));
    expect(await screen.findByText(PROVIDERS_FAILED_HEADING)).toBeTruthy();
    const reason = screen.getByText(/HTTP 404 from .*\/auth\/methods/);
    expect(reason.closest(ERROR)).toBeNull();
    expect(screen.getByRole("button", { name: TRY_AGAIN })).toBeTruthy();
    expect(screen.getByLabelText(USERNAME_LABEL)).toBeTruthy();
  });

  it("should offer no retry of the providers under a login error", async () => {
    let served = 0;
    const core = await serveAuth(["password", "oidc"], null, () => (served += 1));
    await renderWithStatus(GUARDED, {
      client,
      status: rejected(new InvalidCredentialsError("invalid credentials")),
      preloadedState: {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          cores: { [core.key]: core },
          order: [core.key],
          selected: core.key,
        },
      },
    });
    const note = () => getBySelector(document.body, ERROR);
    await vi.waitFor(() => expect(served).toBeGreaterThanOrEqual(2));
    await expectAlways(() => {
      expect(note().textContent).toBe("Incorrect username or password.");
      expect(screen.queryByRole("button", { name: TRY_AGAIN })).toBeNull();
    });
  });

  it("should keep the provider failure over a login error without a password form", async () => {
    const core = await serveAuth(["oidc"], null);
    await renderWithStatus(GUARDED, {
      client,
      status: rejected(new AuthError("invalid client secret")),
      preloadedState: {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          cores: { [core.key]: core },
          order: [core.key],
          selected: core.key,
        },
      },
    });
    expect(await screen.findByText(PROVIDERS_FAILED_HEADING)).toBeTruthy();
    expect(screen.getByRole("button", { name: TRY_AGAIN })).toBeTruthy();
    expect(screen.queryByText("invalid client secret")).toBeNull();
  });

  it("should keep the error and the focused retry while a retry runs", async () => {
    let release = (): void => {};
    let gate = Promise.resolve();
    await renderLogin(
      await serveAuth(["oidc"], null, undefined, undefined, () => gate),
    );
    fireEvent.click(await screen.findByText(ALPHA.name));
    const retry = await screen.findByRole("button", { name: TRY_AGAIN });
    gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    retry.focus();
    fireEvent.click(retry);
    await vi.waitFor(() => expect(retry.getAttribute("aria-disabled")).toBe("true"));
    expect(retry.isConnected).toBe(true);
    expect(document.activeElement).toBe(retry);
    expect(screen.getByText(PROVIDERS_FAILED_HEADING)).toBeTruthy();
    expect(screen.queryByText(INVITE_CONTROL)).toBeNull();
    release();
    await vi.waitFor(() => expect(retry.getAttribute("aria-disabled")).toBeNull());
    expect(document.activeElement).toBe(retry);
  });

  it("should offer no invite code once the providers fail to load", async () => {
    await renderLogin(await serveAuth(["oidc"], null));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByText(PROVIDERS_FAILED_HEADING);
    await expectAlways(() => expect(screen.queryByText(INVITE_CONTROL)).toBeNull());
  });

  it("should go back to the Cores after a failed provider read hides the invite", async () => {
    let release = (): void => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const core = await serveAuth(["oidc"], null, undefined, undefined, held);
    const { container } = await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    fireEvent.click(await screen.findByText(INVITE_CONTROL));
    await screen.findByLabelText(INVITE_LABEL);
    release();
    await screen.findByText(PROVIDERS_FAILED_HEADING);
    expect(screen.queryByLabelText(INVITE_LABEL)).toBeNull();
    fireEvent.click(getBySelector(container, BACK));
    expect(await screen.findByText(BETA.name)).toBeTruthy();
  });

  it("should start a browser login through a provider", async () => {
    const core = await serveAuth(
      ["oidc"],
      [
        {
          provider: "company-sso",
          issuer: "https://sso.example.com",
          authorizationEndpoint: "https://sso.example.com/authorize",
          clientId: "synnax",
        },
      ],
    );
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    fireEvent.click(await screen.findByText("Log in with company-sso"));
    await vi.waitFor(() =>
      expect(
        JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}"),
      ).toMatchObject({ core: ALPHA.key, provider: "company-sso" }),
    );
    sessionStorage.clear();
  });

  it("should offer no invite code on an OIDC Core with no provider", async () => {
    await renderLogin(await serveAuth(["oidc"], []));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByText("No way to log in");
    await expectAlways(() => expect(screen.queryByText(INVITE_CONTROL)).toBeNull());
  });

  it("should offer no invite code while the Core accepts no login", async () => {
    await renderLogin(await serveAuth(["api_key"], []));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByText("No way to log in");
    await expectAlways(() => expect(screen.queryByText(INVITE_CONTROL)).toBeNull());
  });

  describe("an invite redeemed with a password", () => {
    const redeemWithPassword = async (password = "invited-password"): Promise<void> => {
      expect(await screen.findByText("Choose a username and password")).toBeTruthy();
      fireEvent.change(screen.getByLabelText(USERNAME_LABEL), {
        target: { value: "ada" },
      });
      fireEvent.change(screen.getByLabelText("Password"), {
        target: { value: password },
      });
      fireEvent.click(screen.getByText("Redeem invite"));
    };

    it("should offer only the password on a Core that accepts only passwords", async () => {
      const { core } = await serveInvites({ methods: ["password"], providers: [] });
      await renderLogin(core);
      await typeInviteCode();
      expect(await screen.findByText("Choose a username and password")).toBeTruthy();
      expect(screen.queryByText(/^Log in with /)).toBeNull();
    });

    it("should let a password manager make the password, but not fill it", async () => {
      const { core } = await serveInvites({ methods: ["password"], providers: [] });
      await renderLogin(core);
      await typeInviteCode();
      const username = screen.getByLabelText<HTMLInputElement>(USERNAME_LABEL);
      const password = screen.getByLabelText<HTMLInputElement>("Password");
      expect(username.autocomplete).toBe("username");
      expect(password.autocomplete).toBe("new-password");
      expect(password.form).toBe(username.form);
    });

    it("should offer it on a Core without providers", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
      });
      await renderLogin(core);
      await typeInviteCode();
      expect(await screen.findByText("Redeem invite")).toBeTruthy();
      expect(screen.queryByText("Log in with company-sso")).toBeNull();
    });

    it("should show the invite code above the username", async () => {
      const { core } = await serveInvites({ methods: ["password", "oidc"] });
      await renderLogin(core);
      await typeInviteCode();
      const field = screen.getByLabelText(INVITE_LABEL);
      expect(
        field.compareDocumentPosition(screen.getByLabelText(USERNAME_LABEL)) &
          Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });

    it("should set the credentials and open the session", async () => {
      const { server, core } = await serveInvites({ methods: ["password", "oidc"] });
      // the session wrapper builds a client from the raw record, which a token-only
      // record does not satisfy; the production params drop its empty username
      const { store } = await renderLogin(core, createConsoleWrapper, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() => expect(store.getState().core.selected).toBe(core.key));
      expect(server.redeemed).toEqual([
        {
          token: INVITE_CODE,
          credentials: { username: "ada", password: "invited-password" },
          cookie: false,
        },
      ]);
      expect(server.sessionsCreated).toBe(0);
      const record = store.getState().core.cores[core.key];
      expect(record.token).toBe("sys_invited");
      expect(record.password).toBe("");
      expect(store.getState()[Session.Link.SLICE_NAME].invite).toBeNull();
    });

    it("should show the Core's refusal of a username and keep the invite", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        usernameTaken: true,
      });
      const { container, store } = await renderLogin(core, undefined, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).textContent).toContain(
          "This username is taken. Choose another one.",
        ),
      );
      expect(store.getState().core.selected).toBeUndefined();
      expect(store.getState()[Session.Link.SLICE_NAME].invite).not.toBeNull();
    });

    it("should say that the invited user already has a password", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        passwordSet: true,
      });
      const { container, store } = await renderLogin(core, undefined, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).textContent).toContain(
          "This user already has a password. Log in with it instead.",
        ),
      );
      expect(store.getState().core.selected).toBeUndefined();
    });

    it("should show the Core's text for a refusal that names no password", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        passwordsOff: true,
      });
      const { container } = await renderLogin(core, undefined, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).textContent).toContain(
          "the password method is off",
        ),
      );
    });

    it("should drop a refusal once the person goes back to login", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        inviteRefused: true,
      });
      const { container } = await renderLogin(core);
      await typeInviteCode();
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).classList).not.toContain(GHOST),
      );
      fireEvent.click(getBySelector(container, BACK));
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).classList).toContain(GHOST),
      );
    });

    it("should hold going back and the providers while a redeem runs", async () => {
      const hold = createHold("/auth/oidc/invite/redeem-password");
      const { server, core } = await serveInvites({
        methods: ["password", "oidc"],
        inviteRefused: true,
        hold,
      });
      const { container } = await renderLogin(core);
      await typeInviteCode();
      await redeemWithPassword();
      await vi.waitFor(() => expect(server.held).toBe(1));
      expect(getBySelector(container, BACK).getAttribute("aria-disabled")).toBe("true");
      await vi.waitFor(() =>
        expect(
          findButton("Log in with company-sso").getAttribute("aria-disabled"),
        ).toBe("true"),
      );
      fireEvent.click(getBySelector(container, BACK));
      hold.release();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).classList).not.toContain(GHOST),
      );
      expect(screen.getByText("Choose a username and password")).toBeTruthy();
    });

    it("should hold the button while a redeem runs", async () => {
      const hold = createHold("/auth/oidc/invite/redeem-password");
      const { server, core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        hold,
      });
      const { store } = await renderLogin(core, createConsoleWrapper, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(findButton("Redeem invite").getAttribute("aria-disabled")).toBe("true"),
      );
      fireEvent.click(screen.getByText("Redeem invite"));
      hold.release();
      await vi.waitFor(() => expect(store.getState().core.selected).toBe(core.key));
      expect(server.redeemed).toHaveLength(1);
    });

    it("should leave the session to a cookie on a page the Core serves", async () => {
      page.served = true;
      onTestFinished(() => {
        page.served = false;
      });
      const { server, core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
      });
      const { store } = await renderLogin(core, createConsoleWrapper, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      await redeemWithPassword();
      await vi.waitFor(() => expect(store.getState().core.selected).toBe(core.key));
      expect(server.redeemed[0].cookie).toBe(true);
      expect(store.getState().core.cores[core.key].token).toBeUndefined();
    });

    it("should refuse a short password, but let a login use it", async () => {
      const { server, core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
      });
      const { container, store } = await renderLogin(core);
      fireEvent.click(await screen.findByText(ALPHA.name));
      expect(await screen.findByText("Log in")).toBeTruthy();
      expect(screen.queryByText("Use 15 to 256 characters")).toBeNull();
      fireEvent.click(getBySelector(container, BACK));
      await typeInviteCode();
      expect(await screen.findByText("Use 15 to 256 characters")).toBeTruthy();
      await redeemWithPassword("short");
      const refusal = "Password must be at least 15 characters long";
      expect(await screen.findByText(refusal)).toBeTruthy();
      expect(server.redeemed).toHaveLength(0);
      fireEvent.click(getBySelector(container, BACK));
      await vi.waitFor(() => expect(screen.queryByText(refusal)).toBeNull());
      fireEvent.click(await screen.findByText("Log in"));
      await vi.waitFor(() => expect(store.getState().core.selected).toBe(core.key));
    });

    it("should not redeem without an invite code", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
      });
      await renderLogin(core);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText(INVITE_CONTROL));
      expect(await screen.findByText("Redeem invite")).toBeTruthy();
      expect(findButton("Redeem invite").getAttribute("aria-disabled")).toBe("true");
    });

    it("should explain a refused invite code and open no session", async () => {
      const { core } = await serveInvites({
        methods: ["password", "oidc"],
        providers: [],
        inviteRefused: true,
      });
      const { container, store, statuses } = await renderLogin(core);
      await typeInviteCode();
      await redeemWithPassword();
      await vi.waitFor(() =>
        expect(getBySelector(container, ERROR).textContent).toBe(
          "This invite code is not valid. Ask your administrator for a new one.",
        ),
      );
      expect(statuses()).toEqual([]);
      expect(store.getState().core.selected).toBeUndefined();
    });
  });

  it("should show the invite code field above the providers once asked", async () => {
    const { core } = await serveInvites();
    await renderLogin(core);
    fireEvent.click(await screen.findByText(ALPHA.name));
    fireEvent.click(await screen.findByText(INVITE_CONTROL));
    const field = await screen.findByLabelText(INVITE_LABEL);
    expect(screen.queryByText(INVITE_CONTROL)).toBeNull();
    const provider = await screen.findByText("Log in with company-sso");
    expect(
      field.compareDocumentPosition(provider) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should keep the invite code off the address of a browser login", async () => {
    const { core } = await serveInvites();
    await renderLogin(core);
    onTestFinished(() => sessionStorage.clear());
    await enterInviteCode();
    await vi.waitFor(() =>
      expect(
        JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}"),
      ).toMatchObject({ purpose: "invite", invite: INVITE_CODE, core: core.key }),
    );
    expect(window.location.href).not.toContain(INVITE_CODE);
  });

  describe("an invite a link brought", () => {
    const renderLinked = async () => {
      const { core } = await serveInvites();
      onTestFinished(() => sessionStorage.clear());
      return await renderLogin(core, undefined, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
    };

    it("should open on its Core with the code shown", async () => {
      await renderLinked();
      const field = await screen.findByLabelText(INVITE_LABEL);
      expect(field).toHaveProperty("value", INVITE_CODE);
      expect(field).toHaveProperty("readOnly", true);
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() =>
        expect(
          JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}"),
        ).toMatchObject({ purpose: "invite", invite: INVITE_CODE, core: ALPHA.key }),
      );
    });

    it("should drop the code and stay on its Core when the person goes back", async () => {
      const { container, store } = await renderLinked();
      await screen.findByLabelText(INVITE_LABEL);
      fireEvent.click(getBySelector(container, BACK));
      expect(await screen.findByText(INVITE_CONTROL)).toBeTruthy();
      expect(screen.queryByText(BETA.name)).toBeNull();
      expect(store.getState()[Session.Link.SLICE_NAME].invite).toBeNull();
    });
  });

  it("should go back only from an invite code on a page a Core serves", async () => {
    const { core } = await serveInvites();
    page.serving = core;
    onTestFinished(() => {
      page.serving = null;
    });
    const { container } = await renderLogin(core);
    fireEvent.click(await screen.findByText(INVITE_CONTROL));
    await screen.findByLabelText(INVITE_LABEL);
    fireEvent.click(getBySelector(container, BACK));
    expect(await screen.findByText(INVITE_CONTROL)).toBeTruthy();
    expect(container.querySelector(BACK)).toBeNull();
  });

  it("should go back from an invite code to the login, then to the Cores", async () => {
    const { core } = await serveInvites();
    const { container } = await renderLogin(core);
    await typeInviteCode();
    fireEvent.click(getBySelector(container, BACK));
    expect(await screen.findByText(INVITE_CONTROL)).toBeTruthy();
    expect(screen.queryByLabelText(INVITE_LABEL)).toBeNull();
    expect(screen.queryByText(BETA.name)).toBeNull();
    fireEvent.click(getBySelector(container, BACK));
    expect(await screen.findByText(BETA.name)).toBeTruthy();
  });

  it("should drop a redeemed token when a password logs in", async () => {
    const alpha = { ...ALPHA, token: "sys_invited" };
    const { store } = await renderLogin(alpha);
    fireEvent.click(await screen.findByText(ALPHA.name));
    fireEvent.change(await screen.findByLabelText(USERNAME_LABEL), {
      target: { value: "ada" },
    });
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "secret" },
    });
    fireEvent.click(screen.getByText("Log in"));
    await vi.waitFor(() =>
      expect(store.getState().core.cores[ALPHA.key].password).toBe("secret"),
    );
    expect(store.getState().core.cores[ALPHA.key].token).toBeUndefined();
  });

  it("should return to the Core list from the credentials", async () => {
    const { container } = await renderLogin();
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByLabelText(USERNAME_LABEL);
    fireEvent.click(getBySelector(container, BACK));
    expect(await screen.findByText(BETA.name)).toBeTruthy();
    expect(screen.queryByLabelText(USERNAME_LABEL)).toBeNull();
  });

  const renderRejected = async (
    error: Error,
    invite: Session.Link.SliceState["invite"] = null,
  ): Promise<HTMLElement> => {
    const { wrapper } = await createStatusConsoleWrapper({
      client,
      status: rejected(error),
      preloadedState: {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          cores: { [ALPHA.key]: ALPHA },
          order: [ALPHA.key],
          selected: ALPHA.key,
        },
        [Session.Link.SLICE_NAME]: { ...Session.Link.ZERO_SLICE_STATE, invite },
      },
    });
    const { container } = render(GUARDED, { wrapper });
    await screen.findByLabelText(USERNAME_LABEL);
    return container;
  };

  it.each([
    [
      "a wrong password",
      new InvalidCredentialsError("invalid credentials"),
      "Incorrect username or password.",
    ],
    [
      "an ended session",
      new SessionEndedError("session ended"),
      "Your session ended. Log in again.",
    ],
    [
      "an invalid token",
      new InvalidTokenError("invalid token"),
      "Your session ended. Log in again.",
    ],
    [
      "a revoked session",
      new SessionRevokedError("session revoked"),
      "Your session was logged out. Log in again.",
    ],
    [
      "a changed password",
      new PasswordChangedError("password changed"),
      "Your password changed. Log in with the new one.",
    ],
    [
      "an expired token",
      new ExpiredTokenError("expired token"),
      "Your session was idle for too long. Log in again.",
    ],
    [
      "a login the provider refused",
      new ProviderRefusedError("the provider refused the login"),
      PROVIDER_REFUSED,
    ],
    [
      "an account with no user",
      new AccountUnlinkedError("no user is linked to the account"),
      ACCOUNT_UNLINKED,
    ],
    [
      "an unknown auth error",
      new AuthError("authentication service unavailable"),
      "authentication service unavailable",
    ],
  ])("should explain %s under the Log in button", async (_, error, message) => {
    const container = await renderRejected(error);
    const note = getBySelector(container, ERROR);
    expect(note.textContent).toBe(message);
    expect(note.classList).not.toContain(GHOST);
    expect(screen.getByRole("alert")).toBe(note);
    const button = screen.getByRole("button", { name: /Log in/ });
    expect(button.closest("form")?.nextElementSibling).toBe(note);
  });

  it("should focus the empty password after a wrong password", async () => {
    await renderRejected(new InvalidCredentialsError("invalid credentials"));
    const password = getBySelector(document.body, "input[type='password']");
    expect(password).toHaveProperty("value", "");
    expect(document.activeElement).toBe(password);
  });

  it("should focus the username of an invite after a wrong password", async () => {
    await renderRejected(new InvalidCredentialsError("invalid credentials"), {
      core: ALPHA.key,
      code: "syi_code",
    });
    expect(await screen.findByText("Choose a username and password")).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByLabelText(USERNAME_LABEL));
  });

  it("should focus the username after an ended session", async () => {
    await renderRejected(new SessionEndedError("session ended"));
    expect(document.activeElement).toBe(await screen.findByLabelText(USERNAME_LABEL));
  });

  it("should show the error above the providers", async () => {
    const core = await serveAuth(["password", "oidc"], [PROVIDER]);
    await renderWithStatus(GUARDED, {
      client,
      status: rejected(new InvalidCredentialsError("invalid credentials")),
      preloadedState: {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          cores: { [core.key]: core },
          order: [core.key],
          selected: core.key,
        },
      },
    });
    const provider = await screen.findByText("Log in with company-sso");
    const note = screen.getByRole("alert");
    expect(note.textContent).toBe("Incorrect username or password.");
    expect(
      note.compareDocumentPosition(provider) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("should name the button that goes back", async () => {
    await renderRejected(new InvalidCredentialsError("invalid credentials"));
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(await screen.findByText("Add a Core")).toBeTruthy();
  });

  it("should explain a rejected provider login on a passwordless Core", async () => {
    const core = await serveAuth(["oidc"], [PROVIDER]);
    const { wrapper } = await createStatusConsoleWrapper({
      client,
      status: rejected(new AuthError("invalid client secret")),
      preloadedState: {
        [Session.Core.SLICE_NAME]: {
          ...Session.Core.ZERO_SLICE_STATE,
          cores: { [core.key]: core },
          order: [core.key],
          selected: core.key,
        },
      },
    });
    render(GUARDED, { wrapper });
    expect(await screen.findByText("Log in with company-sso")).toBeTruthy();
    expect(screen.getByText("invalid client secret")).toBeTruthy();
  });

  it("should show a Core's login error only on that Core's form", async () => {
    const { store, setStatus } = await renderWithStatus(GUARDED, {
      client,
      status: rejected(new InvalidCredentialsError("invalid credentials")),
      preloadedState: TWO_CORES,
    });
    const note = () => getBySelector(document.body, ERROR);
    await screen.findByLabelText(USERNAME_LABEL);
    expect(note().textContent).toBe("Incorrect username or password.");
    fireEvent.click(getBySelector(document.body, BACK));
    fireEvent.click(await screen.findByText(BETA.name));
    await screen.findByDisplayValue("grace");
    expect(note().classList).toContain(GHOST);
    const password = getBySelector(document.body, "input[type='password']");
    fireEvent.change(password, { target: { value: "wrong" } });
    fireEvent.click(screen.getByRole("button", { name: /Log in/ }));
    expect(Session.Core.selectSelected(store.getState())?.key).toBe(BETA.key);
    setStatus(rejected(new AuthError("Beta refused the login")));
    expect((await screen.findByText("Beta refused the login")).closest(ERROR)).toBe(
      note(),
    );
  });

  it("should clear a login error when the user leaves the form", async () => {
    await renderWithStatus(GUARDED, {
      client,
      status: rejected(new InvalidCredentialsError("invalid credentials")),
      preloadedState: TWO_CORES,
    });
    const note = () => getBySelector(document.body, ERROR);
    await screen.findByLabelText(USERNAME_LABEL);
    expect(note().textContent).toBe("Incorrect username or password.");
    fireEvent.click(getBySelector(document.body, BACK));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByDisplayValue("ada");
    expect(note().classList).toContain(GHOST);
  });

  it("should give why the CNSA 2.0 proxy did not start after the user goes back", async () => {
    runtime.tlsProxyError = TLS_PROXY_ERROR;
    onTestFinished(() => {
      runtime.tlsProxyError = undefined;
    });
    await renderLogin({ ...ALPHA, insecure: false, cnsa2: true });
    fireEvent.click(await screen.findByText(BETA.name));
    await screen.findByDisplayValue("grace");
    fireEvent.click(getBySelector(document.body, BACK));
    fireEvent.click(await screen.findByText(ALPHA.name));
    await screen.findByDisplayValue("ada");
    expectProxyReason(getBySelector(document.body, ERROR));
  });

  it("should keep the error space empty before any login", async () => {
    const container = await renderRejected(
      new MissingCredentialsError("no credentials, API key, token, or cookie"),
    );
    expect(getBySelector(container, ERROR).classList).toContain(GHOST);
    expect(screen.queryByText(/no credentials/)).toBeNull();
  });

  describe("a provider login the person did not finish", () => {
    const returnWith = (query: string): void => {
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose: "login",
          core: ALPHA.key,
          provider: "company-sso",
          verifier: "verifier",
          state: "s",
          redirectUri: "http://localhost:3000/",
        }),
      );
      window.history.replaceState(null, "", `/?${query}&state=s`);
      onTestFinished(() => {
        sessionStorage.clear();
        window.history.replaceState(null, "", "/");
      });
    };

    // the page of a Core opens its login card, not the Core list
    const renderServed = async () => {
      page.serving = ALPHA;
      onTestFinished(() => {
        page.serving = null;
      });
      return await renderLogin();
    };

    it("should give the provider's reason on the card alone", async () => {
      returnWith("error=access_denied&error_description=Denied");
      const { statuses } = await renderServed();
      await expectNotice("Denied. Log in again.", "warning");
      expect(statuses()).toEqual([]);
    });

    it("should show another error of the provider on the card alone", async () => {
      returnWith("error=server_error");
      const { statuses } = await renderServed();
      await expectNotice(
        "The provider refused the login: server_error. Log in again, or ask your " +
          "administrator for help.",
      );
      expect(statuses()).toEqual([]);
    });

    it("should clear the notice once the person logs in again", async () => {
      returnWith("error=access_denied");
      await renderServed();
      await expectNotice(UNFINISHED, "warning");
      fireEvent.change(await screen.findByLabelText("Password"), {
        target: { value: "my-long-password" },
      });
      fireEvent.click(findButton("Log in"));
      expect(screen.queryByText(UNFINISHED)).toBeNull();
    });

    it("should report an unfinished login when the Core list shows", async () => {
      returnWith("error=access_denied");
      const { statuses } = await renderLogin();
      await expectNotFinished(
        statuses,
        "You cancelled the login, or the provider refused it.",
      );
    });
  });

  describe("on desktop", () => {
    beforeEach(() => {
      runtime.engine = "tauri";
    });

    afterEach(() => {
      runtime.engine = "web";
    });

    const FAILED = "Failed to log in with company-sso";

    it("should save the session and log in through a provider", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER], undefined, "sys_token");
      const ipc = fakeDesktop();
      const { store } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() =>
        expect(store.getState().core.cores[core.key].lastLogin).toBeDefined(),
      );
      expect(store.getState().core.selected).toBe(core.key);
      expect(Object.fromEntries(ipc.saved)).toEqual({
        [`http://@127.0.0.1:${core.port}#${core.key}`]: "sys_token",
      });
    });

    it("should not show another Core's error during a provider login", async () => {
      const beta = {
        ...(await serveAuth(["password", "oidc"], [PROVIDER])),
        key: BETA.key,
        name: BETA.name,
      };
      let waited = false;
      fakeDesktop(() => (waited = true), "error=access_denied");
      await renderWithStatus(GUARDED, {
        client,
        status: rejected(new InvalidCredentialsError("invalid credentials")),
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [ALPHA.key]: ALPHA, [beta.key]: beta },
            order: [ALPHA.key, beta.key],
            selected: ALPHA.key,
          },
        },
      });
      await screen.findByLabelText(USERNAME_LABEL);
      fireEvent.click(getBySelector(document.body, BACK));
      fireEvent.click(await screen.findByText(BETA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() => expect(waited).toBe(true));
      expect(getBySelector(document.body, ERROR).classList).toContain(GHOST);
    });

    it("should show a denied provider login on the card", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER]);
      fakeDesktop(undefined, "error=access_denied&error_description=Denied");
      const { statuses } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await expectNotice("Denied. Log in again.", "warning");
      expect(statuses().map((s) => s.message)).not.toContain(FAILED);
    });

    it.each([
      ["the provider refused", "sy.auth.provider_refused", PROVIDER_REFUSED],
      ["that has no user", "sy.auth.account_unlinked", ACCOUNT_UNLINKED],
    ])("should explain a login %s on the card", async (_, refusal, message) => {
      const { core } = await serveInvites({ loginRefusal: refusal });
      fakeDesktop();
      const { statuses } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await expectNotice(message);
      expect(statuses().map((s) => s.message)).not.toContain(FAILED);
    });

    it("should tell a refused account from a refused invite code", async () => {
      const { core } = await serveInvites({ loginRefusal: "sy.auth.provider_refused" });
      fakeDesktop();
      await renderLogin(core, createConsoleWrapper);
      await enterInviteCode();
      await expectNotice(PROVIDER_REFUSED);
    });

    // a desktop whose provider login waits until the spec finishes it
    const fakeWaitingDesktop = () => {
      const saved = new Map<string, string>();
      const waiting = Promise.withResolvers<() => void>();
      mockWindows("main");
      mockIPC(async (cmd, args) => {
        const { account, secret, state } = args as Record<string, string>;
        switch (cmd) {
          case "plugin:app|version":
            return "0.0.0";
          case "keychain_set":
            saved.set(account, secret);
            return undefined;
          case "oidc_secrets":
            return OIDC_SECRETS;
          case "oidc_listen":
            return 4242;
          case "oidc_wait":
            return await new Promise<string>((resolve) =>
              waiting.resolve(() => resolve(`code=abc&state=${state}`)),
            );
          default:
            return undefined;
        }
      });
      onTestFinished(clearMocks);
      return { saved, waiting: waiting.promise };
    };

    it("should save no session for a provider login ended by going back", async () => {
      const { server, core } = await serveInvites();
      const { saved, waiting } = fakeWaitingDesktop();
      const { store } = await renderLogin(core, createConsoleWrapper, BETA, {
        core: core.key,
        code: INVITE_CODE,
      });
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      const finish = await waiting;
      fireEvent.click(getBySelector(document.body, BACK));
      finish();
      expect(await screen.findByText(INVITE_CONTROL)).toBeTruthy();
      await expectAlways(() => expect(server.redeemed).toEqual([]));
      expect(saved.size).toBe(0);
      expect(store.getState()[Session.Link.SLICE_NAME].invite).toBeNull();
    });

    it("should save no session for a provider login ended by going back to the Cores", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER], undefined, "sys_token");
      const { saved, waiting } = fakeWaitingDesktop();
      const { container, store } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      const finish = await waiting;
      fireEvent.click(getBySelector(container, BACK));
      finish();
      expect(await screen.findByText(BETA.name)).toBeTruthy();
      await expectAlways(() =>
        expect(store.getState().core.cores[core.key].lastLogin).toBeUndefined(),
      );
      expect(saved.size).toBe(0);
    });
    it("should let a new provider login replace one still waiting", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER], undefined, "sys_token");
      const saved = new Map<string, string>();
      let replace: (() => void) | undefined;
      let waits = 0;
      mockWindows("main");
      mockIPC(async (cmd, args) => {
        const { account, secret, state } = args as Record<string, string>;
        switch (cmd) {
          case "plugin:app|version":
            return "0.0.0";
          case "keychain_set":
            saved.set(account, secret);
            return undefined;
          case "oidc_secrets":
            return OIDC_SECRETS;
          case "oidc_listen":
            replace?.();
            return 4242;
          case "oidc_wait":
            waits += 1;
            if (waits > 1) return `code=abc&state=${state}`;
            return await new Promise<string>((_, reject) => {
              replace = () => reject(new Error("a newer login replaced this one"));
            });
          default:
            return undefined;
        }
      });
      onTestFinished(clearMocks);
      const { store, statuses } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() => expect(waits).toBe(1));
      fireEvent.click(screen.getByText("Log in with company-sso"));
      await vi.waitFor(() =>
        expect(store.getState().core.cores[core.key].lastLogin).toBeDefined(),
      );
      expect(statuses().map((s) => s.message)).not.toContain(FAILED);
      expect(Object.fromEntries(saved)).toEqual({
        [`http://@127.0.0.1:${core.port}#${core.key}`]: "sys_token",
      });
    });

    it("should redeem an invite code and save the session", async () => {
      const { server, core } = await serveInvites();
      const ipc = fakeDesktop();
      const { store } = await renderLogin(core, createConsoleWrapper);
      await enterInviteCode();
      await vi.waitFor(() =>
        expect(store.getState().core.cores[core.key].lastLogin).toBeDefined(),
      );
      expect(store.getState().core.selected).toBe(core.key);
      expect(server.redeemed).toEqual([
        expect.objectContaining({
          token: INVITE_CODE,
          credentials: expect.objectContaining({ code: "abc" }),
        }),
      ]);
      expect(server.sessionsCreated).toBe(0);
      expect(Object.fromEntries(ipc.saved)).toEqual({
        [`http://@127.0.0.1:${core.port}#${core.key}`]: "sys_invited",
      });
    });

    it("should save the session of an invite redeemed with a password", async () => {
      const { server, core } = await serveInvites({ methods: ["password", "oidc"] });
      const ipc = fakeDesktop();
      const { store } = await renderLogin(core, createConsoleWrapper);
      await typeInviteCode();
      fireEvent.change(await screen.findByLabelText(USERNAME_LABEL), {
        target: { value: "ada" },
      });
      fireEvent.change(screen.getByLabelText("Password"), {
        target: { value: "invited-password" },
      });
      fireEvent.click(screen.getByText("Redeem invite"));
      await vi.waitFor(() => expect(store.getState().core.selected).toBe(core.key));
      expect(server.redeemed).toHaveLength(1);
      expect(Object.fromEntries(ipc.saved)).toEqual({
        [`http://@127.0.0.1:${core.port}#${core.key}`]: "sys_invited",
      });
    });

    it("should offer a password login after a keychain failure on a redeem", async () => {
      const { core } = await serveInvites({ methods: ["password", "oidc"] });
      fakeDesktop(undefined, undefined, true);
      const { container, statuses } = await renderLogin(core, createConsoleWrapper);
      await typeInviteCode();
      fireEvent.change(await screen.findByLabelText(USERNAME_LABEL), {
        target: { value: "ada" },
      });
      fireEvent.change(screen.getByLabelText("Password"), {
        target: { value: "invited-password" },
      });
      fireEvent.click(screen.getByText("Redeem invite"));
      await vi.waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            message: "Failed to save session",
            description: expect.stringMatching(
              /^Your username and password work now\. Log in with them\. .*[^.]\.$/,
            ),
          }),
        ),
      );
      expect(statuses().map((s) => s.message)).not.toContain(
        "Failed to redeem invite code",
      );
      expect(screen.queryByText("Redeem invite")).toBeNull();
      expect(screen.getByText("Log in")).toBeDefined();
      expect(getBySelector(container, ERROR).classList).toContain(GHOST);
    });

    it("should explain a refused invite code and open no session", async () => {
      const { core } = await serveInvites({ inviteRefused: true });
      const ipc = fakeDesktop();
      const { store, statuses } = await renderLogin(core, createConsoleWrapper);
      await enterInviteCode();
      await vi.waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            message: "Failed to redeem invite code",
            description: expect.stringMatching(
              /^This invite code is not valid\. Ask your administrator for a new one\.: /,
            ),
          }),
        ),
      );
      expect(ipc.saved.size).toBe(0);
      expect(store.getState().core.selected).toBeUndefined();
      expect(store.getState().core.cores[core.key].lastLogin).toBeUndefined();
    });

    it("should show a cancelled provider login on the card", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER]);
      const ipc = fakeDesktop(undefined, "error=access_denied");
      const { store } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await expectNotice(UNFINISHED, "warning");
      expect(ipc.saved.size).toBe(0);
      expect(store.getState().core.cores[core.key].lastLogin).toBeUndefined();
    });

    it("should let the user retry a login the Core rejects", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER]);
      const ipc = fakeDesktop();
      const { store, statuses } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() =>
        expect(statuses().map((s) => s.message)).toContain(FAILED),
      );
      fireEvent.click(screen.getByText("Log in with company-sso"));
      await vi.waitFor(() => expect(ipc.listens).toBe(2));
      expect(ipc.saved.size).toBe(0);
      expect(store.getState().core.cores[core.key].lastLogin).toBeUndefined();
    });

    it("should name a failed provider login by its brand", async () => {
      const google = { ...PROVIDER, provider: "google" };
      const core = await serveAuth(["oidc"], [google]);
      fakeDesktop();
      const { statuses } = await renderLogin(core, createConsoleWrapper);
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with Google"));
      await vi.waitFor(() =>
        expect(statuses().map((s) => s.message)).toContain(
          "Failed to log in with Google",
        ),
      );
    });

    it("should refuse a login when the Core's address changed during it", async () => {
      const core = await serveAuth(["oidc"], [PROVIDER], undefined, "sys_token");
      let move = (): void => {};
      fakeDesktop(() => move());
      const { store, statuses } = await renderLogin(core, createConsoleWrapper);
      move = () => store.dispatch(Session.Core.set({ ...core, port: core.port + 1 }));
      fireEvent.click(await screen.findByText(ALPHA.name));
      fireEvent.click(await screen.findByText("Log in with company-sso"));
      await vi.waitFor(() =>
        expect(statuses()).toContainEqual(
          expect.objectContaining({
            message: FAILED,
            description: expect.stringContaining("address changed"),
          }),
        ),
      );
      expect(store.getState().core.cores[core.key].lastLogin).toBeUndefined();
    });
  });
});
