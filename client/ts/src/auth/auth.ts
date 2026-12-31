// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Context,
  type Middleware,
  type Next,
  type UnaryClient,
  Unreachable,
  viaTLSProxy,
} from "@synnaxlabs/freighter";
import { errors, url, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { apiKey } from "@/auth/apikey";
import { oidc } from "@/auth/oidc";
import { password } from "@/auth/password";
import { session } from "@/auth/session";
import {
  type Credentials,
  credentialsZ,
  type Method,
  methodZ,
  type OIDCCredentials,
  oidcCredentialsZ,
  type Proof,
  proofZ,
  type Session,
  type SessionKey,
  sessionZ,
} from "@/auth/types.gen";
import { env } from "@/env";
import {
  APIKeyUnavailableError,
  AuthError,
  BusyError,
  createErrorsMiddleware,
  ExpiredTokenError,
  InvalidTokenError,
  MissingCredentialsError,
  PasswordChangedError,
  SessionEndedError,
  SessionRevokedError,
  ValidationError,
} from "@/errors";
import type { resource } from "@/resource";
import { Transport } from "@/transport";
import { user } from "@/user";

const createReqZ = z.object({ proof: proofZ, cookie: z.boolean().optional() });
const createResZ = z.object({
  token: zod.sensitive(z.string()),
  session: sessionZ,
  user: user.userZ.optional(),
});
const redeemInviteReqZ = z.object({
  token: zod.sensitive(z.string()),
  credentials: oidcCredentialsZ,
  cookie: z.boolean().optional(),
});
const redeemInviteWithPasswordReqZ = redeemInviteReqZ.extend({
  credentials: credentialsZ.extend(password.plaintextZ.shape),
});
const renewResZ = z.object({ session: sessionZ, user: user.userZ.optional() });
const rotateAPIKeyReqZ = z.object({ token: zod.sensitive(z.string()) });
const rotateAPIKeyResZ = z.object({
  token: zod.sensitive(z.string()),
  key: apiKey.apiKeyZ,
});

const oidcLoginZ = z.object({
  /** provider is the name of the provider. */
  provider: z.string(),
  /** issuer is the provider's issuer URL, which the links of its accounts hold. */
  issuer: z.string(),
  /** authorizationEndpoint is the provider's login address. */
  authorizationEndpoint: z.string(),
  /** clientId is the Core's client ID at the provider. */
  clientId: z.string(),
});
/** OIDCLogin is where to send a person to log in through a provider. */
export interface OIDCLogin extends z.infer<typeof oidcLoginZ> {}

const METHODS_ENDPOINT = "/auth/methods";
const SESSION_CREATE_ENDPOINT = "/auth/session/create";
const SESSION_RENEW_ENDPOINT = "/auth/session/renew";
const API_KEY_ROTATE_ENDPOINT = "/auth/api-key/rotate";

/** The routes the client sends to as it opens, keeps, and ends a session. */
export const SESSION_ENDPOINTS = [
  SESSION_CREATE_ENDPOINT,
  SESSION_RENEW_ENDPOINT,
  session.RETRIEVE_ENDPOINT,
  session.DELETE_ENDPOINT,
] as const;

// routes the Core serves without a token, so a request to one never logs in
const TOKENLESS_ENDPOINTS = [
  METHODS_ENDPOINT,
  SESSION_CREATE_ENDPOINT,
  oidc.invite.REDEEM_ENDPOINT,
  oidc.invite.REDEEM_WITH_PASSWORD_ENDPOINT,
];

// a newer Core may accept methods this client does not know, so they are dropped, and
// a Core older than OpenID Connect sends no providers
const methodsResZ = z.object({
  methods: z
    .unknown()
    .array()
    .transform((ms) =>
      ms.flatMap((m) => {
        const r = methodZ.safeParse(m);
        return r.success ? [r.data] : [];
      }),
    ),
  providers: oidcLoginZ.array().default([]),
});

/** The address of a Core, for a request that needs no session. */
export interface TokenlessParams {
  host: string;
  port: number | string;
  /** Whether to connect without TLS, to a Core that runs with --insecure. */
  insecure?: boolean;
  /** @deprecated Use insecure. Removed in 0.64. */
  secure?: boolean;
  /** The base URL of a TLS proxy to the Core. See the tlsProxy of the Synnax client. */
  tlsProxy?: string;
}

/**
 * Creates a client for the routes a Core serves without a session. Create one per Core
 * address and reuse it across requests.
 * @throws {ValidationError} if insecure and the deprecated secure disagree.
 */
export const createTokenlessClient = (params: TokenlessParams): UnaryClient => {
  const { host, port } = params;
  const address = new url.URL({ host, port: Number(port) });
  const transport = new Transport({
    url: address,
    insecure: env.resolveInsecure(params) ?? false,
    connector: params.tlsProxy == null ? undefined : viaTLSProxy(params.tlsProxy),
  });
  transport.use(createErrorsMiddleware(address));
  return transport.unaryNoRetry;
};

const sendMethods = async (client: UnaryClient): Promise<z.infer<typeof methodsResZ>> =>
  await client.send(METHODS_ENDPOINT, {}, z.object({}), methodsResZ);

/**
 * Retrieves the login methods a Core accepts, without logging in.
 * @param client - A client from {@link createTokenlessClient}.
 * @throws {Unreachable} if the Core cannot be reached.
 */
export const retrieveMethods = async (client: UnaryClient): Promise<Method[]> =>
  (await sendMethods(client)).methods;

/**
 * Retrieves where to log in through each OpenID Connect provider of a Core, without
 * logging in. It is empty when the Core does not accept the oidc method.
 * @param client - A client from {@link createTokenlessClient}.
 * @throws {Unreachable} if the Core cannot be reached.
 */
export const retrieveProviders = async (client: UnaryClient): Promise<OIDCLogin[]> =>
  (await sendMethods(client)).providers;

export interface RotatedAPIKey {
  /** The token to log in with. It is the only copy of the key's new secret. */
  token: string;
  /** The rotated key. */
  key: apiKey.APIKey;
}

export interface CreateSessionResult {
  /** The token of the new session. */
  token: string;
  /** The new session. */
  session: Session;
}

/**
 * Opens a session with a proof, without a logged-in client. For a caller that saves the
 * token itself and hands it to clients to resume.
 * @param client - A client from {@link createTokenlessClient}.
 * @throws {AuthError} when the Core rejects the proof.
 * @throws {Unreachable} if the Core cannot be reached.
 */
export const createSession = async (
  client: UnaryClient,
  proof: Proof,
): Promise<CreateSessionResult> => {
  const { token, session } = await client.send(
    SESSION_CREATE_ENDPOINT,
    { proof },
    createReqZ,
    createResZ,
  );
  return { token, session };
};

export interface RedeemInviteParams {
  /** The token of the invite. */
  token: string;
  /** The proof of the provider account to link to the invited user. */
  credentials: OIDCCredentials;
  /** Whether the Core keeps the session's token in a cookie the client never sees. */
  cookie?: boolean;
}

/**
 * Links a provider account to the invited user and opens a session, without a logged-in
 * client. An invite works once. With cookie set, the returned token is empty.
 * @param client - A client from {@link createTokenlessClient}.
 * @throws {InvalidCredentialsError} when the token is unknown, used, or expired, or
 * the provider rejects the credentials.
 * @throws {ValidationError} when the Core does not accept the oidc method, the account
 * is already linked, or the user already has a link for the provider.
 * @throws {Unreachable} if the Core cannot be reached.
 */
export const redeemInvite = async (
  client: UnaryClient,
  { token, credentials, cookie }: RedeemInviteParams,
): Promise<CreateSessionResult> => {
  const res = await client.send(
    oidc.invite.REDEEM_ENDPOINT,
    { token, credentials, cookie },
    redeemInviteReqZ,
    createResZ,
  );
  return { token: res.token, session: res.session };
};

export interface RedeemInviteWithPasswordParams extends Omit<
  RedeemInviteParams,
  "credentials"
> {
  /** The username and password the invited user logs in with from now on. */
  credentials: Credentials;
}

/**
 * Gives the invited user its first username and password and opens a session, without
 * a logged-in client. An invite works once. With cookie set, the returned token is
 * empty.
 * @param client - A client from {@link createTokenlessClient}.
 * @throws {InvalidCredentialsError} when the token is unknown, used, or expired.
 * @throws {RepeatedUsernameError} when another user or the Core's root user has the
 * username.
 * @throws {PasswordExistsError} when the user already has a password.
 * @throws {ValidationError} when the Core does not accept the password method, or the
 * password is too common.
 * @throws {Error} when the username is empty or the password does not have 15 to 256
 * characters. The client checks both before it sends the request.
 * @throws {Unreachable} if the Core cannot be reached.
 */
export const redeemInviteWithPassword = async (
  client: UnaryClient,
  { token, credentials, cookie }: RedeemInviteWithPasswordParams,
): Promise<CreateSessionResult> => {
  const res = await client.send(
    oidc.invite.REDEEM_WITH_PASSWORD_ENDPOINT,
    { token, credentials, cookie },
    redeemInviteWithPasswordReqZ,
    createResZ,
  );
  return { token: res.token, session: res.session };
};

const MAX_RETRIES = 3;

// marks a request that carries its own token and never logs in: a logout or a resume.
// The middleware strips it before the request leaves.
const OWN_TOKEN_PARAM = "synnax-own-token";

const RETRY_ON = [InvalidTokenError, ExpiredTokenError, SessionEndedError] as const;

// a person ended the session, so only a person may open the next one with a password
const REVOKED = [SessionRevokedError, PasswordChangedError] as const;

const isRevocation = (err: Error): boolean => REVOKED.some((e) => e.matches(err));

type AuthState =
  { authenticated: false } | { authenticated: true; token: string; session: Session };

/** How a client proves who it is on its first request. One field is enough. */
export interface Authority {
  /** A username and password to log in with. */
  credentials?: Credentials;
  /** An API key to log in with, in place of credentials. */
  apiKey?: string;
  /**
   * An OpenID Connect authorization code to log in with once, in place of credentials.
   * A code works only once, so later logins resume the session it opened.
   */
  oidc?: OIDCCredentials;
  /**
   * Loads an API key to log in with when the authority gives no other proof. Runs on
   * each login until a load succeeds, and again after the Core rejects the key. A
   * rejection fails the login with an APIKeyUnavailableError.
   */
  loadAPIKey?: () => Promise<string>;
  /** The token of an earlier login to resume. */
  token?: string;
  /**
   * Loads the token to resume on each login, in place of every other proof, for a
   * client that shares the session of another one. See {@link Client.liveToken}.
   */
  loadToken?: () => Promise<string>;
  /** Whether the Core keeps the token in a cookie the client never sees. */
  cookie?: boolean;
  /** Whether the session outlives the client, so closing the client leaves it open. */
  persistent?: boolean;
}

/** Login outcome hooks. */
export interface Observer {
  /**
   * Fires with the user after every successful login, before onSuccess, and with
   * undefined when setCredentials drops the user.
   */
  onUser?: (user: user.User | undefined) => void;
  /**
   * Fires with the session's key after every successful login, and after setting a
   * password opens a new session.
   */
  onSuccess?: (session: SessionKey) => void;
  /**
   * Fires on a definitive credential rejection, and when the Core keeps rejecting fresh
   * sessions after every token retry. Never fires for a token error a retry fixes.
   */
  onFailure?: (error: Error) => void;
}

export class Client {
  readonly apiKeys: apiKey.Client;
  readonly sessions: session.Client;
  readonly passwords: password.Client;
  readonly oidc: oidc.Client;
  private readonly client: UnaryClient;
  private credentials?: Credentials;
  private apiKey?: string;
  private oidcCredentials?: OIDCCredentials;
  private loadAPIKey?: () => Promise<string>;
  private resumeToken?: string;
  private readonly loadToken?: () => Promise<string>;
  private readonly cookie: boolean;
  private readonly persistent: boolean;
  private readonly observer: Observer;
  private authState: AuthState = { authenticated: false };
  // why the Core revoked the session, until new credentials are set
  private revocation?: Error;
  // the password change in flight, which settles without an error
  private changing?: Promise<void>;
  authenticating: Promise<Error | null> | undefined;
  private generation = 0;
  // the key of the session this client opened with credentials; a resumed session
  // belongs to whoever saved its token or cookie
  private ownedSession?: string;

  /** @throws {Error} when the authority holds more than one proof. */
  constructor(client: UnaryClient, authority: Authority, observer: Observer = {}) {
    const proofs = [authority.credentials, authority.apiKey, authority.oidc];
    if (proofs.filter((p) => p != null).length > 1)
      throw new Error(
        "Give one of a username and password, an API key, or an OpenID Connect code",
      );
    this.client = client;
    this.credentials =
      authority.credentials == null ? undefined : { ...authority.credentials };
    this.apiKey = authority.apiKey;
    this.oidcCredentials = authority.oidc == null ? undefined : { ...authority.oidc };
    this.loadAPIKey = authority.loadAPIKey;
    this.resumeToken = authority.token;
    this.loadToken = authority.loadToken;
    this.cookie = authority.cookie ?? false;
    this.persistent = authority.persistent ?? false;
    this.observer = observer;
    this.apiKeys = new apiKey.Client(client);
    this.sessions = new session.Client(client);
    this.passwords = new password.Client(client, {
      cookie: this.cookie,
      generation: () => this.generation,
      credential: () => this.session?.credential,
      onChange: (subject, change) => this.updateOwnCredentials(subject, change),
      onSession: (token, replacement) => this.replaceSession(token, replacement),
      onSet: (change) => this.trackChange(change),
      endSession: async (token, stale) => await this.endSession(token, stale.key),
    });
    this.oidc = new oidc.Client(client);
  }

  private updateOwnCredentials(
    subject: resource.ID | undefined,
    change: Partial<Credentials>,
  ): void {
    const own = subject == null || subject.key === this.subject?.key;
    if (own && this.credentials != null) Object.assign(this.credentials, change);
  }

  private trackChange(change: Promise<void>): void {
    const settled = change.catch(() => {});
    this.changing = settled;
    void settled.then(() => {
      if (this.changing === settled) this.changing = undefined;
    });
  }

  private replaceSession(token: string, replacement: Session): void {
    // with no session held, the request's session ended and this one succeeds it
    const succeeds = this.session == null || this.session.key === this.ownedSession;
    if (this.ownedSession != null && succeeds) this.ownedSession = replacement.key;
    this.authState = { authenticated: true, token, session: replacement };
    this.revocation = undefined;
    if (this.resumeToken != null) this.resumeToken = token;
    this.observer.onSuccess?.(replacement.key);
  }

  /** Ends a session with its own token; one the Core already ended counts as ended. */
  private async endSession(token: string, key: string): Promise<void> {
    try {
      await this.sendAs(
        token,
        session.DELETE_ENDPOINT,
        { keys: [key] },
        session.deleteReqZ,
        session.deleteResZ,
      );
    } catch (err) {
      if (!RETRY_ON.some((e) => e.matches(err))) throw errors.fromUnknown(err);
    }
  }

  /** Replaces the stored credentials and clears auth state for a fresh login. */
  setCredentials({ username, password }: Credentials): void {
    this.credentials = { username, password };
    this.apiKey = undefined;
    this.oidcCredentials = undefined;
    this.loadAPIKey = undefined;
    this.resumeToken = undefined;
    this.revocation = undefined;
    this.authState = { authenticated: false };
    this.authenticating = undefined;
    this.generation += 1;
    this.observer.onUser?.(undefined);
  }

  /**
   * Replaces every proof with the token of a session to resume, such as one another
   * client opened, and clears auth state so the next request resumes it.
   */
  setToken(token: string): void {
    this.credentials = undefined;
    this.apiKey = undefined;
    this.oidcCredentials = undefined;
    this.loadAPIKey = undefined;
    this.resumeToken = token;
    this.revocation = undefined;
    this.authState = { authenticated: false };
    this.authenticating = undefined;
    this.generation += 1;
  }

  get authenticated(): boolean {
    return this.authState.authenticated;
  }

  /** Whether the next login can load an API key, so a failed login may work later. */
  get apiKeyLoadable(): boolean {
    return this.loadAPIKey != null;
  }

  /** The session the client holds, once logged in. */
  get session(): Session | undefined {
    return this.authState.authenticated ? this.authState.session : undefined;
  }

  /** The subject the client logged in as, once logged in. */
  get subject(): resource.ID | undefined {
    return this.authState.authenticated ? this.authState.session.subject : undefined;
  }

  get token(): string | undefined {
    return this.authState.authenticated ? this.authState.token : undefined;
  }

  /**
   * Reports activity on the session so it does not idle out, and returns the session
   * the Core sees.
   * @throws {AuthError} when the login before the request fails.
   * @throws {SessionEndedError} when the session ends and the retries run out.
   */
  async renew(): Promise<Session> {
    const generation = this.generation;
    const res = await this.client.send(
      SESSION_RENEW_ENDPOINT,
      undefined,
      z.void(),
      renewResZ,
    );
    // a session another login replaced in the meantime keeps its own record
    if (
      generation === this.generation &&
      this.authState.authenticated &&
      this.authState.session.key === res.session.key
    )
      this.authState = { ...this.authState, session: res.session };
    return res.session;
  }

  /**
   * Checks the session and logs in again when it ended.
   * @returns a token that the Core takes now, or an empty string for a cookie session.
   * @throws {AuthError} when the client cannot log in again.
   */
  async liveToken(): Promise<string> {
    await this.renew();
    return this.token ?? "";
  }

  /**
   * Gives the API key that the client logged in with a new secret. The session stays
   * open, and later logins use the new token. The old token logs in until the new
   * token does. The key lasts as long as it did before, at most the Core's lifetime
   * limit.
   * @throws {ValidationError} when the client did not log in with an API key, or when
   * it loads its key, since the loader keeps giving the old token.
   * @throws {AuthError} when the key has expired.
   */
  async rotateAPIKey(): Promise<RotatedAPIKey> {
    if (this.loadAPIKey != null)
      throw new ValidationError(
        "cannot rotate an API key that the client loads; rotate it where it is stored",
      );
    const generation = this.generation;
    const rotated = await this.client.send(
      API_KEY_ROTATE_ENDPOINT,
      { token: this.apiKey ?? "" },
      rotateAPIKeyReqZ,
      rotateAPIKeyResZ,
    );
    // a logout or new credentials during the request forgot the old key
    if (generation === this.generation) this.apiKey = rotated.token;
    return rotated;
  }

  /**
   * Ends the client's own session and forgets it and the credentials, so later requests
   * fail until new credentials are set. Waits for a login in flight, then ends its
   * session too. A session the Core already ended counts as logged out. A client of a
   * linked Core ends no session, and logs in again on its next request.
   * @throws {Error} when the Core cannot be reached or rejects the delete for another
   * reason.
   */
  async logOut(): Promise<void> {
    // the session belongs to the client that opened the link
    if (this.loadToken != null) return await this.release();
    // a login still in flight would open a session this logout never ends
    if (!this.authState.authenticated) await this.authenticating;
    const { authState } = this;
    if (!authState.authenticated) {
      this.forget();
      return;
    }
    const { key } = authState.session;
    // a request that fails on the ended session must not log in again mid-delete
    this.forget();
    try {
      await this.endSession(authState.token, key);
    } finally {
      // new credentials set during the delete may have opened a session this logout
      // did not end
      if (this.authState.authenticated && this.authState.session.key === key) {
        this.authState = { authenticated: false };
        this.authenticating = undefined;
      }
    }
  }

  /** @deprecated Use `logOut`. The next minor release removes it. */
  async logout(): Promise<void> {
    await this.logOut();
  }

  private forget(): void {
    this.generation += 1;
    this.credentials = undefined;
    this.apiKey = undefined;
    this.oidcCredentials = undefined;
    this.loadAPIKey = undefined;
    this.resumeToken = undefined;
    this.revocation = undefined;
    this.authenticating = undefined;
  }

  /**
   * Lets go of the session when the client closes. A session this client opened with
   * credentials ends unless it is persistent; one resumed from a saved token or cookie
   * stays open for whoever saved it.
   * @throws {Error} if the Core cannot be reached or refuses to end the session.
   */
  async release(): Promise<void> {
    // a login still in flight decides whether this client owns the session
    if (!this.authState.authenticated) await this.authenticating;
    const owned =
      this.authState.authenticated && this.authState.session.key === this.ownedSession;
    if (owned && !this.persistent) return await this.logOut();
    this.authState = { authenticated: false };
    this.authenticating = undefined;
  }

  /** Sends a request that carries the given token and never logs in or retries. */
  private async sendAs<RQ extends z.ZodType, RS extends z.ZodType>(
    token: string,
    target: string,
    req: z.input<RQ>,
    reqZ: RQ,
    resZ: RS,
  ): Promise<z.output<RS>> {
    return await this.client.send(target, req, reqZ, resZ, {
      [OWN_TOKEN_PARAM]: token,
    });
  }

  /**
   * Logs in with the credentials, API key, or OpenID Connect code, or resumes the
   * session a token or cookie names. A token the Core rejects is forgotten, so the next
   * attempt needs a proof; a Core that cannot be reached has not rejected it.
   */
  private async login(): Promise<Error | null> {
    // a login is stale once a setCredentials or the new session of a password change
    // overtakes it: its result must not touch the state or reach the observer
    const generation = this.generation;
    const stale = (): boolean => generation !== this.generation || this.authenticated;
    try {
      let state: AuthState;
      let owned: string | undefined;
      let u: user.User | undefined;
      let spentCode = false;
      if (this.loadAPIKey != null && this.proof() == null) {
        let key: string;
        try {
          key = await this.loadAPIKey();
        } catch (e) {
          const err = errors.fromUnknown(e);
          throw new APIKeyUnavailableError(err.message, { cause: err });
        }
        if (stale()) return null;
        this.apiKey = key;
      }
      const proof = this.proof();
      if (proof != null) {
        const res = await this.client.send(
          SESSION_CREATE_ENDPOINT,
          { proof, cookie: this.cookie || undefined },
          createReqZ,
          createResZ,
        );
        spentCode = proof.method === "oidc";
        state = { authenticated: true, token: res.token, session: res.session };
        u = res.user;
        owned = res.session.key;
      } else if (this.loadToken != null || this.resumeToken != null || this.cookie) {
        // a cookie session has no token; the browser attaches the cookie
        const token = (await this.loadToken?.()) ?? this.resumeToken ?? "";
        const res = await this.resume(token);
        state = { authenticated: true, token, session: res.session };
        u = res.user;
        // the token a spent code left names the session this client opened
        owned = res.session.key === this.ownedSession ? res.session.key : undefined;
      } else
        throw new MissingCredentialsError(
          "no credentials, API key, token, or cookie to log in with",
        );
      if (stale()) return null;
      // a code works once, so a later login resumes the session it opened
      if (spentCode) {
        this.oidcCredentials = undefined;
        this.resumeToken = state.token;
      }
      this.authState = state;
      this.ownedSession = owned;
      this.observer.onUser?.(u);
      this.observer.onSuccess?.(state.session.key);
      return null;
    } catch (err) {
      const parsed = errors.fromUnknown(err);
      if (stale()) return null;
      this.authState = { authenticated: false };
      // a busy Core did not check the proof, so the next login sends it again
      if (AuthError.matches(parsed) && !BusyError.matches(parsed)) {
        // the Core spent or refused the code; a Core that was not reached did neither
        this.oidcCredentials = undefined;
        this.resumeToken = undefined;
        // the client that opened the link can log in again
        if (this.loadToken == null && isRevocation(parsed)) this.revocation = parsed;
        // the next login loads a key again
        if (this.loadAPIKey != null) this.apiKey = undefined;
        this.observer.onFailure?.(parsed);
      }
      return parsed;
    }
  }

  private async resume(token: string): Promise<z.output<typeof renewResZ>> {
    const renew = async () =>
      await this.sendAs(token, SESSION_RENEW_ENDPOINT, undefined, z.void(), renewResZ);
    try {
      return await renew();
    } catch (err) {
      // The token works on the Core that passes the calls on. That Core opens a new
      // session on the linked Core after the linked Core refused the last one.
      const parsed = errors.fromUnknown(err);
      if (this.loadToken != null && RETRY_ON.some((e) => e.matches(parsed)))
        return await renew();
      throw parsed;
    }
  }

  /**
   * Whether a login can work after the Core revokes the session: with an API key, which
   * works until it is deleted, or with the token of the client that opened a link, which
   * may have logged in again.
   */
  private get reopens(): boolean {
    return this.apiKey != null || this.loadAPIKey != null || this.loadToken != null;
  }

  private proof(): Proof | undefined {
    if (this.credentials != null) return { method: "password", ...this.credentials };
    if (this.apiKey != null) return { method: "api_key", key: this.apiKey };
    if (this.oidcCredentials != null)
      return { method: "oidc", ...this.oidcCredentials };
    return undefined;
  }

  middleware(): Middleware {
    // retries count per request: the login a retry issues passes through this same
    // middleware, so a shared counter would reset on its success
    const attempt = async (
      reqCtx: Context,
      next: Next,
      retries: number,
    ): Promise<Context> => {
      const own = reqCtx.params[OWN_TOKEN_PARAM];
      if (own != null) {
        delete reqCtx.params[OWN_TOKEN_PARAM];
        if (own !== "") reqCtx.params.Authorization = `Bearer ${own}`;
        return await next(reqCtx);
      }
      const tokenless = TOKENLESS_ENDPOINTS.some((t) => reqCtx.target.endsWith(t));
      if (this.revocation != null && !this.authenticated && !tokenless)
        throw this.revocation;
      // a login that a setCredentials made stale resolves without authenticating
      while (!this.authenticated && !tokenless) {
        this.authenticating ??= this.login();
        const err = await this.authenticating;
        if (err != null) {
          // clear the memoized failure so the next request retries the login
          this.authenticating = undefined;
          throw err;
        }
      }
      // a cookie session has no token to send; the browser attaches the cookie
      const { authState, generation } = this;
      if (authState.authenticated && authState.token !== "")
        reqCtx.params.Authorization = `Bearer ${authState.token}`;
      try {
        return await next(reqCtx);
      } catch (err) {
        const parsed = errors.fromUnknown(err);
        // the browser dropped the cookie, so the session is over
        const cookieLost =
          MissingCredentialsError.matches(parsed) &&
          authState.authenticated &&
          authState.token === "";
        if (cookieLost && this.proof() == null) {
          if (this.authState === authState) {
            this.authState = { authenticated: false };
            this.authenticating = undefined;
          }
          const ended = new SessionEndedError(parsed.message, { cause: parsed });
          if (generation === this.generation) this.observer.onFailure?.(ended);
          throw ended;
        }
        // A Core that passes a stream on refuses it before the socket opens, and the
        // runtime hides the reason. A call logs in again, or throws the reason.
        if (
          this.loadToken != null &&
          reqCtx.protocol === "websocket" &&
          Unreachable.matches(parsed) &&
          retries === 0
        ) {
          await this.renew();
          return await attempt(reqCtx, next, retries + 1);
        }
        if (!cookieLost && !RETRY_ON.some((e) => e.matches(parsed))) throw parsed;
        // The Core ends the old session, with no reason, before it answers a password
        // change of this client, so the answer can still bring the next session.
        if (
          InvalidTokenError.matches(parsed) &&
          !SessionRevokedError.matches(parsed) &&
          !reqCtx.target.endsWith(password.SET_ENDPOINT)
        )
          await this.changing;
        if (this.authState === authState && !this.reopens && isRevocation(parsed)) {
          this.authState = { authenticated: false };
          this.authenticating = undefined;
          this.revocation = parsed;
          this.observer.onFailure?.(parsed);
          throw parsed;
        }
        if (retries < MAX_RETRIES) {
          // an ended stream does not say why, so the retry asks with the same token
          const unexplained = SessionEndedError.matches(parsed) && !this.reopens;
          // only the session this request carried is dead; a login that finished in
          // the meantime holds a different one
          if (this.authState === authState && !unexplained) {
            this.authState = { authenticated: false };
            this.authenticating = undefined;
          }
          return await attempt(reqCtx, next, retries + 1);
        }
        // the Core rejects every fresh session, so logging in again cannot fix it. A
        // session from before a setCredentials says nothing about the new credentials.
        if (generation === this.generation) this.observer.onFailure?.(parsed);
        throw parsed;
      }
    };
    return async (reqCtx, next) => await attempt(reqCtx, next, 0);
  }
}
