// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Local auth servers for jsdom specs. A browser spec cannot start one, so it stubs
// fetch instead.

import { createServer, type RequestListener } from "node:http";
import type { AddressInfo } from "node:net";

import { type access, auth, type resource, type Synnax } from "@synnaxlabs/client";
import { onTestFinished } from "vitest";

/** The subject of every session a local auth server opens. */
export const LOCAL_SUBJECT: resource.ID = {
  type: "user",
  key: "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f",
};

const SESSION = {
  key: "8b7c3e52-6f0a-4c1d-9e2b-3a4f5d6e7f80",
  subject: LOCAL_SUBJECT,
  credential: "2d3e4f5a-6b7c-4d8e-9f0a-1b2c3d4e5f60",
  lastActive: 0,
};

const USER = {
  key: LOCAL_SUBJECT.key,
  name: "Local",
  rootUser: false,
  role: "4f5a6b7c-8d9e-4f0a-9b1c-2d3e4f5a6b7c",
};

type LocalAddress = auth.TokenlessParams & { port: number };

// the server closes when the test finishes
const listen = async (listener: RequestListener): Promise<LocalAddress> => {
  const server = createServer(listener);
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  onTestFinished(
    async () =>
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
        // an idle keep-alive connection would hold the close open
        server.closeAllConnections();
      }),
  );
  return { host: "127.0.0.1", port: (server.address() as AddressInfo).port };
};

/** An invite as it crosses the wire. */
export interface LocalInvite {
  key: string;
  user: string;
  expiry: number;
}

/** A body of a redeem request, as it crossed the wire. */
export interface LocalRedeem {
  token: string;
  credentials: unknown;
  cookie?: boolean;
}

/** A set of requests that a local server holds. */
export interface Hold {
  /** The ends of the paths to hold. */
  endpoints: string[];
  /** Resolves when the server may answer. */
  until: Promise<void>;
  /** Lets the server answer. */
  release: () => void;
}

/** Creates a {@link Hold}, for a spec that acts while a request is running. */
export const createHold = (...endpoints: string[]): Hold => {
  const { promise, resolve } = Promise.withResolvers<void>();
  return { endpoints, until: promise, release: resolve };
};

/** What a local auth server holds and how it answers. */
export interface ServeOIDCParams {
  methods?: string[];
  providers?: auth.OIDCLogin[];
  /** Fails every methods request, so no read of the providers ends. */
  methodsFailed?: boolean;
  links?: auth.oidc.Link[];
  /** The type of the validation error that every link is refused with. */
  linkRefusal?: string;
  invites?: LocalInvite[];
  /** The type of the auth error that every provider login and redeem is refused with. */
  loginRefusal?: string;
  /** Refuses every invite code, as for an unknown, expired, or used one. */
  inviteRefused?: boolean;
  /** Refuses every username a password redeem chooses, as for a taken one. */
  usernameTaken?: boolean;
  /** Refuses every password redeem, as for an invited user that has a password. */
  passwordSet?: boolean;
  /** Refuses every password redeem, as a Core with password login off does. */
  passwordsOff?: boolean;
  /** Refuses to renew a session until an invite opens one, as for an expired cookie. */
  cookieExpired?: boolean;
  /** Requests to answer only after their release. */
  hold?: Hold;
  /** What the session's user may do to every user. */
  userActions?: access.Action[];
}

export interface OIDCServer {
  address: LocalAddress;
  /** The links the server holds. */
  links: auth.oidc.Link[];
  /** The credentials of every link request, as they crossed the wire. */
  linked: unknown[];
  /** The invites the server holds. */
  invites: LocalInvite[];
  /** Every redeem request, through a provider or with a password. */
  redeemed: LocalRedeem[];
  /** The number of session requests, which an invite must not make. */
  sessionsCreated: number;
  /** The number of policy requests, which a permission check waits for. */
  policyReads: number;
  /** The number of requests that reached the hold. */
  held: number;
}

const refuseLogin = (type: string) => ({
  status: 400,
  body: { type, data: "login refused" },
});

/**
 * Starts a local server that answers the session, methods, policy, provider link, and
 * invite requests, because no test Core accepts a provider. Every other request fails.
 * @returns The server, which closes when the test finishes.
 */
export const serveOIDC = async ({
  methods = ["password", "oidc"],
  providers = [],
  methodsFailed = false,
  links = [],
  linkRefusal,
  invites = [],
  loginRefusal,
  inviteRefused = false,
  usernameTaken = false,
  passwordSet = false,
  passwordsOff = false,
  cookieExpired = false,
  hold,
  userActions = [],
}: ServeOIDCParams = {}): Promise<OIDCServer> => {
  const state = {
    links: [...links],
    linked: [] as unknown[],
    invites: [...invites],
    redeemed: [] as LocalRedeem[],
    sessionsCreated: 0,
    policyReads: 0,
    held: 0,
  };
  const answerInvite = (path: string, body: string): { body: unknown } | undefined => {
    if (path.endsWith("/auth/oidc/invite/retrieve"))
      return { body: { invites: state.invites } };
    if (path.endsWith("/auth/oidc/invite/delete")) {
      const { keys } = JSON.parse(body) as { keys: string[] };
      state.invites = state.invites.filter((i) => !keys.includes(i.key));
      return { body: {} };
    }
    if (path.endsWith("/auth/oidc/invite/create")) {
      const { user } = JSON.parse(body) as { user: string };
      const invite = { key: crypto.randomUUID(), user, expiry: 1 };
      state.invites = [invite];
      return { body: { token: `syi_${invite.key}`, invite } };
    }
    return undefined;
  };
  const answer = (path: string, body: string): { status?: number; body: unknown } => {
    if (path.endsWith("/auth/methods"))
      return methodsFailed
        ? { status: 500, body: { message: "methods failed" } }
        : { body: { methods, providers } };
    if (path.endsWith("/auth/session/create")) {
      if (loginRefusal != null) return refuseLogin(loginRefusal);
      state.sessionsCreated += 1;
      return { body: { token: "sys_local", session: SESSION, user: USER } };
    }
    if (path.endsWith("/auth/session/retrieve"))
      return { body: { sessions: [SESSION] } };
    if (path.endsWith("/auth/session/delete")) return { body: {} };
    if (path.endsWith("/auth/session/renew")) {
      if (cookieExpired && state.redeemed.length === 0)
        return {
          status: 400,
          body: { type: "sy.auth.invalid-credentials", data: "invalid credentials" },
        };
      return { body: { session: SESSION, user: USER } };
    }
    if (path.endsWith("/access/policy/retrieve")) {
      state.policyReads += 1;
      const policy = {
        key: "3e4f5a6b-7c8d-4e9f-8a1b-2c3d4e5f6a7b",
        name: "Local",
        objects: [{ type: "user", key: "" }],
        actions: userActions,
        role: USER.role,
      };
      return { body: { policies: [policy] } };
    }
    if (path.endsWith("/auth/oidc/retrieve")) return { body: { links: state.links } };
    if (
      path.endsWith("/auth/oidc/invite/redeem") ||
      path.endsWith("/auth/oidc/invite/redeem-password")
    ) {
      const redeem = JSON.parse(body) as LocalRedeem;
      state.redeemed.push(redeem);
      if (loginRefusal != null) return refuseLogin(loginRefusal);
      if (inviteRefused)
        return {
          status: 400,
          body: { type: "sy.auth.invalid-credentials", data: "invalid credentials" },
        };
      if (usernameTaken && path.endsWith("/redeem-password"))
        return {
          status: 400,
          body: {
            type: "sy.auth.repeated-username",
            data: "username ada already exists",
          },
        };
      if (passwordsOff && path.endsWith("/redeem-password"))
        return {
          status: 400,
          body: { type: "sy.validation", data: "the password method is off" },
        };
      if (passwordSet && path.endsWith("/redeem-password"))
        return {
          status: 400,
          body: {
            type: "sy.auth.password_exists",
            data: "user:ada: password already exists",
          },
        };
      const token = redeem.cookie === true ? "" : "sys_invited";
      return { body: { token, session: SESSION, user: USER } };
    }
    const invite = answerInvite(path, body);
    if (invite != null) return invite;
    if (path.endsWith("/auth/oidc/unlink")) {
      const { keys } = JSON.parse(body) as { keys: string[] };
      state.links = state.links.filter((l) => !keys.includes(l.key));
      return { body: {} };
    }
    if (!path.endsWith("/auth/oidc/link")) return { status: 404, body: {} };
    const { credentials } = JSON.parse(body) as {
      credentials: auth.OIDCCredentials;
    };
    state.linked.push(credentials);
    if (linkRefusal != null)
      return { status: 400, body: { type: linkRefusal, data: "link refused" } };
    const issuer = providers.find((p) => p.provider === credentials.provider)?.issuer;
    const link = {
      key: crypto.randomUUID(),
      user: LOCAL_SUBJECT.key,
      issuer: issuer ?? credentials.provider,
      account: "new-account",
      label: "ada@example.com",
    };
    state.links.push(link);
    return { body: { link } };
  };
  const address = await listen((req, res) => {
    const chunks: Buffer[] = [];
    req.on("data", (chunk: Buffer) => chunks.push(chunk));
    req.on("end", () => {
      const path = req.url ?? "";
      const respond = (): void => {
        const { status = 200, body } = answer(path, Buffer.concat(chunks).toString());
        res.statusCode = status;
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify(body));
      };
      if (hold?.endpoints.some((e) => path.endsWith(e)) !== true) {
        respond();
        return;
      }
      state.held += 1;
      void hold.until.then(respond);
    });
  });
  return {
    address,
    get links() {
      return state.links;
    },
    linked: state.linked,
    get invites() {
      return state.invites;
    },
    redeemed: state.redeemed,
    get sessionsCreated() {
      return state.sessionsCreated;
    },
    get policyReads() {
      return state.policyReads;
    },
    get held() {
      return state.held;
    },
  };
};

/**
 * Makes a client of the test Core ask a local server about providers and links, for a
 * spec that needs real permissions and a provider link together.
 */
export const pointAtOIDC = (client: Synnax, { address }: OIDCServer): void => {
  Object.assign(client.params, address);
  Object.assign(client.auth, {
    oidc: new auth.oidc.Client(
      auth.createTokenlessClient({ ...address, insecure: true }),
    ),
  });
};
