// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";

const tauri = vi.hoisted(() => ({
  invoke: vi.fn(async (cmd: string, args?: unknown): Promise<unknown> => {
    tauri.calls.push({ cmd, args });
    if (cmd === "oidc_secrets") {
      if (tauri.secretsFailure != null) throw tauri.secretsFailure;
      return OIDC_SECRETS;
    }
    if (cmd === "oidc_listen") return 4242;
    if (cmd === "oidc_wait") return tauri.query ?? `code=abc&state=${tauri.state}`;
    return undefined;
  }),
  calls: [] as Array<{ cmd: string; args: unknown }>,
  proofs: [] as unknown[],
  names: [] as unknown[],
  tokenless: [] as unknown[],
  opened: [] as string[],
  state: "",
  query: undefined as string | undefined,
  secretsFailure: undefined as Error | undefined,
}));
const runtime = vi.hoisted((): { engine: "web" | "tauri"; tlsProxy?: string } => ({
  engine: "tauri",
}));
vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, runtime);
});
vi.mock("@synnaxlabs/client", async (importOriginal) => {
  const client = await importOriginal<{
    auth: { createTokenlessClient: (params: unknown) => unknown };
  }>();
  return {
    ...client,
    auth: {
      ...client.auth,
      createTokenlessClient: (params: unknown) => {
        tauri.tokenless.push(params);
        return client.auth.createTokenlessClient(params);
      },
      redeemInviteWithPassword: async () => ({ token: "sys_token" }),
      redeemInvite: async (_: unknown, { name }: { name?: string }) => {
        tauri.names.push(name);
        return { token: "sys_token" };
      },
      createSession: async (_: unknown, proof: unknown, name?: string) => {
        tauri.proofs.push(proof);
        tauri.names.push(name);
        return { token: "sys_token", session: {} };
      },
    },
  };
});
vi.mock("@tauri-apps/api/core", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  invoke: tauri.invoke,
}));
vi.mock("@/platform/runtime/openExternal", () => ({
  openExternal: async (url: string) => {
    tauri.opened.push(url);
    tauri.state = new URL(url).searchParams.get("state") ?? "";
  },
}));

import { Core } from "@/platform/core";
import { OIDC_SECRETS } from "@/platform/core/testutil";
import { pinLocationOrigin, TLS_PROXY } from "@/testutil";

const LOGIN = {
  provider: "idp",
  issuer: "https://idp.example.com",
  authorizationEndpoint: "https://idp.example.com/authorize?tenant=a",
  clientId: "synnax",
};

const sha256 = async (s: string): Promise<string> =>
  btoa(
    String.fromCharCode(
      ...new Uint8Array(
        await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s)),
      ),
    ),
  )
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");

const SCRIPT_LOGIN = { ...LOGIN, authorizationEndpoint: "javascript:alert(1)" };

describe("oidc", () => {
  afterEach(() => {
    sessionStorage.clear();
    window.history.replaceState(null, "", "/");
  });

  describe("logInDesktop", () => {
    const core = { key: "alpha", host: "localhost", port: 9090, insecure: true };
    afterEach(() => {
      tauri.query = undefined;
      tauri.secretsFailure = undefined;
    });

    it("should exchange the loopback code and save the session's token", async () => {
      await Core.logInDesktop(core, LOGIN);
      const proof = tauri.proofs[tauri.proofs.length - 1] as Record<string, string>;
      expect(proof).toMatchObject({
        method: "oidc",
        provider: "idp",
        code: "abc",
        verifier: OIDC_SECRETS.verifier,
        redirectUri: "http://127.0.0.1:4242/callback",
      });
      const opened = new URL(tauri.opened[tauri.opened.length - 1]);
      expect(opened.origin + opened.pathname).toBe("https://idp.example.com/authorize");
      expect(Object.fromEntries(opened.searchParams)).toEqual({
        tenant: "a",
        response_type: "code",
        client_id: "synnax",
        redirect_uri: "http://127.0.0.1:4242/callback",
        scope: "openid profile",
        code_challenge: OIDC_SECRETS.challenge,
        code_challenge_method: "S256",
        state: OIDC_SECRETS.state,
      });
      expect(tauri.calls).toContainEqual({
        cmd: "oidc_wait",
        args: { port: 4242, state: OIDC_SECRETS.state },
      });
      expect(tauri.calls).toContainEqual({
        cmd: "keychain_set",
        args: { account: "http://@localhost:9090#alpha", secret: "sys_token" },
      });
    });

    it("should open no login page when the shell cannot make the secrets", async () => {
      tauri.secretsFailure = new Error("the FIPS module did not load");
      const opened = tauri.opened.length;
      await expect(Core.logInDesktop(core, LOGIN)).rejects.toBe(tauri.secretsFailure);
      expect(tauri.opened).toHaveLength(opened);
    });

    it("should open the session of a CNSA 2.0 Core through the TLS proxy", async () => {
      runtime.tlsProxy = TLS_PROXY;
      onTestFinished(() => {
        runtime.tlsProxy = undefined;
      });
      await Core.logInDesktop({ ...core, insecure: false, cnsa2: true }, LOGIN);
      expect(tauri.tokenless[tauri.tokenless.length - 1]).toEqual({
        host: "localhost",
        port: 9090,
        insecure: false,
        tlsProxy: `${TLS_PROXY}/cnsa2`,
      });
    });

    it("should name the Console in the session, also for an invite", async () => {
      tauri.names = [];
      await Core.logInDesktop(core, LOGIN);
      await Core.logInDesktop(core, LOGIN, "invite");
      expect(tauri.names).toEqual([Core.clientName(), Core.clientName()]);
    });

    it("should reject a redirect for another login", async () => {
      tauri.query = "code=abc&state=other";
      await expect(Core.logInDesktop(core, LOGIN)).rejects.toThrow(
        "The login redirect does not belong to this login",
      );
    });

    it("should report the provider's error", async () => {
      tauri.query = "error=server_error&error_description=Broken";
      await expect(Core.logInDesktop(core, LOGIN)).rejects.toThrow("Broken");
    });

    it("should report a denied login as not finished", async () => {
      tauri.query = "error=access_denied&error_description=Denied";
      await expect(Core.logInDesktop(core, LOGIN)).rejects.toThrow(
        Core.UnfinishedLoginError,
      );
    });

    it("should refuse a login address that is not HTTPS or HTTP", async () => {
      await expect(Core.logInDesktop(core, SCRIPT_LOGIN)).rejects.toThrow(
        "must use HTTPS or HTTP",
      );
    });
  });

  describe("redeemInviteWithPassword", () => {
    it("should redeem on a CNSA 2.0 Core through the TLS proxy", async () => {
      runtime.tlsProxy = TLS_PROXY;
      onTestFinished(() => {
        runtime.tlsProxy = undefined;
      });
      const core = { key: "alpha", host: "localhost", port: 9090, insecure: false };
      await Core.redeemInviteWithPassword({ ...core, cnsa2: true }, "invite", {
        username: "ada",
        password: "invited-password",
      });
      expect(tauri.tokenless[tauri.tokenless.length - 1]).toEqual({
        host: "localhost",
        port: 9090,
        insecure: false,
        tlsProxy: `${TLS_PROXY}/cnsa2`,
      });
    });
  });

  describe("authorizeDesktop", () => {
    it("should return the proof without opening a session", async () => {
      const proofs = tauri.proofs.length;
      expect(await Core.authorizeDesktop(LOGIN)).toMatchObject({
        provider: "idp",
        code: "abc",
        redirectUri: "http://127.0.0.1:4242/callback",
      });
      expect(tauri.proofs).toHaveLength(proofs);
    });
  });

  describe("beginBrowserLogin", () => {
    it("should leave with the challenge of the saved verifier", async () => {
      const assign = pinLocationOrigin("https://core.example.com");
      const calls = tauri.calls.length;
      await Core.beginBrowserLogin("alpha", LOGIN);
      const pending = JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}");
      expect(pending.verifier).toMatch(/^[A-Za-z0-9_-]{43}$/);
      expect(pending.state).toMatch(/^[A-Za-z0-9_-]{43}$/);
      expect(pending.state).not.toBe(pending.verifier);
      const left = new URL(assign.mock.calls[0][0]);
      expect(Object.fromEntries(left.searchParams)).toMatchObject({
        code_challenge: await sha256(pending.verifier),
        state: pending.state,
      });
      expect(tauri.calls).toHaveLength(calls);
    });

    it("should save the verifier for the page the provider returns to", async () => {
      await Core.beginBrowserLogin("alpha", LOGIN);
      const pending = JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}");
      expect(pending).toMatchObject({
        core: "alpha",
        provider: "idp",
        redirectUri: `${window.location.origin}/`,
      });
    });

    it("should refuse a login address that is not HTTPS or HTTP", async () => {
      await expect(Core.beginBrowserLogin("alpha", SCRIPT_LOGIN)).rejects.toThrow(
        "must use HTTPS or HTTP",
      );
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
    });
  });

  describe("beginBrowserInvite", () => {
    it("should keep the invite code for the page the provider returns to", async () => {
      await Core.beginBrowserInvite("alpha", LOGIN, "syi_code");
      const pending = JSON.parse(sessionStorage.getItem("synnax-oidc-login") ?? "{}");
      expect(pending).toMatchObject({
        purpose: "invite",
        invite: "syi_code",
        core: "alpha",
      });
    });
  });

  describe("pendingPurpose", () => {
    it("should report no purpose when no login is in progress", () => {
      expect(Core.pendingPurpose()).toBeUndefined();
    });

    it("should tell a link from a login", async () => {
      await Core.beginBrowserLogin("alpha", LOGIN);
      expect(Core.pendingPurpose()).toBe("login");
      await Core.beginBrowserLogin("alpha", LOGIN, { subject: "user" });
      expect(Core.pendingPurpose()).toBe("link");
      await Core.beginBrowserInvite("alpha", LOGIN, "syi_code");
      expect(Core.pendingPurpose()).toBe("invite");
    });

    it("should give no purpose for a saved login that is not valid", () => {
      sessionStorage.setItem("synnax-oidc-login", "{");
      expect(Core.pendingPurpose()).toBeUndefined();
      expect(sessionStorage.getItem("synnax-oidc-login")).toBe("{");
    });
  });

  describe("a link's return", () => {
    it("should keep the Settings section the link started from for its return", async () => {
      await Core.beginBrowserLogin("alpha", LOGIN, {
        subject: "user",
        section: "users",
      });
      expect(Core.isLinkReturn()).toBe(false);
      expect(Core.pendingSection()).toBeUndefined();
      window.history.replaceState(null, "", "/?error=access_denied&state=s");
      expect(Core.isLinkReturn()).toBe(true);
      expect(Core.pendingSection()).toBe("users");
    });

    it("should not count a login's return as a link's", async () => {
      await Core.beginBrowserLogin("alpha", LOGIN);
      window.history.replaceState(null, "", "/?code=abc&state=s");
      expect(Core.isLinkReturn()).toBe(false);
      expect(Core.pendingSection()).toBeUndefined();
    });
  });

  describe("completeBrowserLogin", () => {
    const pending = (state: string, purpose: Core.Purpose = "login") =>
      sessionStorage.setItem(
        "synnax-oidc-login",
        JSON.stringify({
          purpose,
          core: "alpha",
          provider: "idp",
          verifier: "verifier",
          state,
          redirectUri: "http://localhost:3000/",
        }),
      );

    it("should return nothing on a page that is not a redirect", () => {
      pending("s");
      expect(Core.completeBrowserLogin()).toBeUndefined();
    });

    it("should turn the redirect into credentials and clear it", () => {
      pending("s");
      window.history.replaceState(null, "", "/?code=abc&state=s");
      expect(Core.completeBrowserLogin()).toEqual({
        purpose: "login",
        core: "alpha",
        credentials: {
          provider: "idp",
          code: "abc",
          verifier: "verifier",
          redirectUri: "http://localhost:3000/",
        },
      });
      expect(window.location.search).toBe("");
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
    });

    it("should report the purpose the login began with", () => {
      pending("s", "link");
      window.history.replaceState(null, "", "/?code=abc&state=s");
      expect(Core.completeBrowserLogin()?.purpose).toBe("link");
    });

    it("should hand back the invite code of an invite", async () => {
      await Core.beginBrowserInvite("alpha", LOGIN, "syi_code");
      const { state } = JSON.parse(
        sessionStorage.getItem("synnax-oidc-login") ?? "{}",
      ) as { state: string };
      window.history.replaceState(null, "", `/?code=abc&state=${state}`);
      expect(Core.completeBrowserLogin()).toMatchObject({
        purpose: "invite",
        invite: "syi_code",
      });
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
    });

    it("should reject a redirect for another login", () => {
      pending("s");
      window.history.replaceState(null, "", "/?code=abc&state=other");
      expect(() => Core.completeBrowserLogin()).toThrow(
        "The login redirect does not belong to this login",
      );
      expect(window.location.search).toBe("");
    });

    it("should clear a saved login that is not valid on a page that is not a redirect", () => {
      sessionStorage.setItem("synnax-oidc-login", JSON.stringify({ core: "alpha" }));
      expect(Core.completeBrowserLogin()).toBeUndefined();
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
    });

    it("should clean the address bar on a redirect for a saved login that is not valid", () => {
      sessionStorage.setItem("synnax-oidc-login", "{");
      window.history.replaceState(null, "", "/?code=abc&state=s");
      expect(() => Core.completeBrowserLogin()).toThrow(
        "The saved provider login is not valid",
      );
      expect(window.location.search).toBe("");
      expect(sessionStorage.getItem("synnax-oidc-login")).toBeNull();
    });

    it("should report the provider's error", () => {
      pending("s");
      window.history.replaceState(
        null,
        "",
        "/?error=server_error&error_description=Broken&state=s",
      );
      expect(() => Core.completeBrowserLogin()).toThrow("Broken");
    });

    it("should report a denied login as not finished with the provider's reason", () => {
      pending("s");
      window.history.replaceState(
        null,
        "",
        "/?error=access_denied&error_description=Denied&state=s",
      );
      expect(() => Core.completeBrowserLogin()).toThrow(
        new Core.UnfinishedLoginError("Denied"),
      );
    });

    it("should name both reasons for a denied login without a description", () => {
      pending("s");
      window.history.replaceState(null, "", "/?error=access_denied&state=s");
      expect(() => Core.completeBrowserLogin()).toThrow(
        "You cancelled the login, or the provider refused it.",
      );
    });

    it("should name both reasons for a denied login with a blank description", () => {
      pending("s");
      window.history.replaceState(
        null,
        "",
        "/?error=access_denied&error_description=%20&state=s",
      );
      expect(() => Core.completeBrowserLogin()).toThrow(
        "You cancelled the login, or the provider refused it.",
      );
    });
  });
});
