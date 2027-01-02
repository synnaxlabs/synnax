// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccountUnlinkedError,
  auth,
  AuthError,
  InvalidCredentialsError,
  ProviderRefusedError,
} from "@synnaxlabs/client";
import { binary, errors } from "@synnaxlabs/x";
import { invoke } from "@tauri-apps/api/core";
import * as z from "zod";

import { writeToken } from "@/platform/core/token";
import { Runtime } from "@/platform/runtime";
import { Session } from "@/session";

/** The scopes a login asks the provider for: the ID token, with the `name` claim. */
const SCOPES = "openid profile";

const PENDING_KEY = "synnax-oidc-login";

const INVITE_REFUSED =
  "This invite code is not valid. Ask your administrator for a new one.";

const randomString = (): string =>
  binary.encodeBase64(crypto.getRandomValues(new Uint8Array(32)), {
    alphabet: "base64url",
  });

// the verifier stays here, and the challenge goes to the provider
interface PKCE {
  verifier: string;
  challenge: string;
}

const createPKCE = async (): Promise<PKCE> => {
  const verifier = randomString();
  const digest = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(verifier),
  );
  return {
    verifier,
    challenge: binary.encodeBase64(new Uint8Array(digest), { alphabet: "base64url" }),
  };
};

interface AuthorizeURLArgs {
  login: auth.OIDCLogin;
  redirectUri: string;
  challenge: string;
  state: string;
  nonce: string;
}

// keeps the query values the provider's address already holds
// throws for a scheme other than HTTPS or HTTP, which could run script in the Console
const authorizeURL = ({
  login,
  redirectUri,
  challenge,
  state,
  nonce,
}: AuthorizeURLArgs): string => {
  const url = new URL(login.authorizationEndpoint);
  if (url.protocol !== "https:" && url.protocol !== "http:")
    throw new Error(
      `Login address of ${login.provider} must use HTTPS or HTTP, not ${url.protocol}`,
    );
  Object.entries({
    response_type: "code",
    client_id: login.clientId,
    redirect_uri: redirectUri,
    scope: SCOPES,
    code_challenge: challenge,
    code_challenge_method: "S256",
    state,
    nonce,
  }).forEach(([key, value]) => url.searchParams.set(key, value));
  return url.toString();
};

/**
 * Raised when the provider returns without a code because the person cancelled the
 * login or the provider refused it. Its message says why.
 */
export class UnfinishedLoginError extends errors.createTyped(
  "console.oidc.unfinished",
) {}

/** Raised when the provider returns an error instead of a code. */
class RefusedLoginError extends errors.createTyped("console.oidc.refused") {}

/**
 * @returns why the provider or the Core refused a provider login, and what to do now.
 * Undefined for any other error.
 */
export const providerRefusal = (error: unknown): string | undefined => {
  if (RefusedLoginError.matches(error))
    return (
      `${errors.fromUnknown(error).message} Log in again, or ask your administrator ` +
      "for help."
    );
  if (ProviderRefusedError.matches(error))
    return (
      "The provider refused the login. Log in again. If it fails again, ask your " +
      "administrator to read the cause in the log of the Core."
    );
  if (AccountUnlinkedError.matches(error))
    return "No user is linked to this account. Ask your administrator for an invite code.";
  return undefined;
};

const UNFINISHED = "You cancelled the login, or the provider refused it.";

const asSentence = (text: string): string => (/[.!?]$/.test(text) ? text : `${text}.`);

// throws when the provider refused, or when the redirect belongs to another login
const parseCallback = (query: string, state: string): string => {
  const params = new URLSearchParams(query);
  const error = params.get("error");
  if (error === "access_denied")
    throw new UnfinishedLoginError(
      asSentence(params.get("error_description")?.trim() || UNFINISHED),
    );
  if (error != null) {
    const reason = params.get("error_description")?.trim() || error;
    throw new RefusedLoginError(
      asSentence(`The provider refused the login: ${reason}`),
    );
  }
  const code = params.get("code");
  if (params.get("state") !== state || code == null)
    throw new Error("The login redirect does not belong to this login");
  return code;
};

// the values that the desktop shell makes for one login
interface Secrets extends PKCE {
  state: string;
  nonce: string;
}

/**
 * Proves a provider account from the desktop Console: opens the provider's login page
 * in the browser and waits for it to redirect to a loopback port.
 * @returns The credentials, which the Core accepts once.
 * @throws {UnfinishedLoginError} when the person cancels or the provider denies access.
 * @throws {RefusedLoginError} when the provider returns another error.
 * @throws {Error} when the Console could not load its OpenSSL module, or the person
 * does not finish within five minutes.
 */
export const authorizeDesktop = async (
  login: auth.OIDCLogin,
): Promise<auth.OIDCCredentials> => {
  const { verifier, challenge, state, nonce } = await invoke<Secrets>("oidc_secrets");
  const port = await invoke<number>("oidc_listen");
  const redirectUri = `http://127.0.0.1:${port}/callback`;
  const url = authorizeURL({ login, redirectUri, challenge, state, nonce });
  await Runtime.openExternal(url);
  const query = await invoke<string>("oidc_wait", { port, state });
  const code = parseCallback(query, state);
  return { provider: login.provider, code, verifier, nonce, redirectUri };
};

/**
 * Links the provider account that the credentials prove to the invited user and opens
 * a session, without a logged-in client.
 * @param invite - The invite code.
 * @param cookie - Whether the Core keeps the session's token in a cookie.
 * @returns The session's token, which is empty when the cookie holds it.
 * @throws {ProviderRefusedError} when the provider refuses the proof.
 * @throws {Error} with a message for the person, caused by the Core's error, when the
 * Core refuses the invite code.
 */
export const redeemInvite = async (
  core: Session.Core.Reach,
  invite: string,
  credentials: auth.OIDCCredentials,
  cookie = false,
): Promise<string> => {
  try {
    const client = auth.createTokenlessClient(Session.Core.reachParamsOf(core));
    const { token } = await auth.redeemInvite(client, {
      token: invite,
      credentials,
      cookie,
    });
    return token;
  } catch (e) {
    if (!AuthError.matches(e) || ProviderRefusedError.matches(e))
      throw errors.fromUnknown(e);
    throw new Error(INVITE_REFUSED, { cause: e });
  }
};

/**
 * UnsavedSessionError is thrown when the Core redeemed an invite, but the desktop
 * Console could not save the session's token. The username and password then work.
 */
export class UnsavedSessionError extends errors.createTyped(
  "console.oidc.unsaved_session",
) {}

/**
 * Gives the invited user its first username and password and opens a session, without
 * a logged-in client. The desktop Console saves the session's token in the keychain.
 * @param invite - The invite code.
 * @param cookie - Whether the Core keeps the session's token in a cookie.
 * @returns The session's token, which is empty when the cookie holds it.
 * @throws {Error} with a message for the person, caused by the Core's error, when the
 * Core refuses the invite code.
 * @throws the Core's error when it refuses the username or password.
 * @throws {UnsavedSessionError} when the desktop Console cannot save the token.
 */
export const redeemInviteWithPassword = async (
  core: Pick<Session.Core.Core, "key"> & Session.Core.Reach,
  invite: string,
  credentials: auth.Credentials,
  cookie = false,
): Promise<string> => {
  let token: string;
  try {
    const client = auth.createTokenlessClient(Session.Core.reachParamsOf(core));
    ({ token } = await auth.redeemInviteWithPassword(client, {
      token: invite,
      credentials,
      cookie,
    }));
  } catch (e) {
    if (!InvalidCredentialsError.matches(e)) throw errors.fromUnknown(e);
    throw new Error(INVITE_REFUSED, { cause: e });
  }
  if (Session.Runtime.ENGINE !== "tauri") return token;
  try {
    await writeToken({ ...core, username: "" }, token);
  } catch (e) {
    throw new UnsavedSessionError(errors.fromUnknown(e).message, { cause: e });
  }
  return token;
};

/**
 * Logs in through a provider from the desktop Console: exchanges the proof from
 * {@link authorizeDesktop} for a session and saves the session's token in the keychain.
 * The code never reaches the Core's shared record, so other windows resume the saved
 * session instead of spending the same code.
 * @param invite - An invite code to redeem, which links the account before the session
 * opens.
 * @param signal - Ends the login once aborted, with its abort reason: it then sends
 * nothing more to the Core and saves no token.
 * @throws {UnfinishedLoginError} when the person cancels or the provider denies access.
 * @throws {RefusedLoginError} when the provider returns another error.
 * @throws {ProviderRefusedError} when the provider refuses the code or its ID token is
 * not valid.
 * @throws {AccountUnlinkedError} when no user is linked to the account and there is no
 * invite code.
 * @throws {Error} when the Console could not load its OpenSSL module, the person does
 * not finish within five minutes, or the Core refuses the invite code.
 */
export const logInDesktop = async (
  core: Pick<Session.Core.Core, "key"> & Session.Core.Reach,
  login: auth.OIDCLogin,
  invite?: string,
  signal?: AbortSignal,
): Promise<void> => {
  const credentials = await authorizeDesktop(login);
  signal?.throwIfAborted();
  const client = auth.createTokenlessClient(Session.Core.reachParamsOf(core));
  const token =
    invite == null
      ? (await auth.createSession(client, { method: "oidc", ...credentials })).token
      : await redeemInvite(core, invite, credentials);
  signal?.throwIfAborted();
  // recordLogin clears the username, so the session is saved under the account the
  // record has after it
  await writeToken({ ...core, username: "" }, token);
};

const purposeZ = z.enum(["login", "link", "invite"]);

/**
 * What a provider redirect finishes: a login replaces the session, a link adds the
 * account to the logged-in user, and an invite links the account to the invited user
 * and opens a session.
 */
export type Purpose = z.infer<typeof purposeZ>;

const pendingZ = z.object({
  purpose: purposeZ,
  /** The key of the user who started a link. */
  subject: z.string().optional(),
  /** The Settings section a link started from, which the return shows again. */
  section: z.string().optional(),
  /** The code that redeems an invite. */
  invite: z.string().optional(),
  core: z.string(),
  provider: z.string(),
  verifier: z.string(),
  nonce: z.string(),
  state: z.string(),
  redirectUri: z.string(),
});

type PendingStart = Pick<
  z.infer<typeof pendingZ>,
  "purpose" | "subject" | "section" | "invite"
>;

const leaveForProvider = async (
  core: string,
  login: auth.OIDCLogin,
  start: PendingStart,
): Promise<void> => {
  const { verifier, challenge } = await createPKCE();
  const state = randomString();
  const nonce = randomString();
  const redirectUri = `${window.location.origin}/`;
  const url = authorizeURL({ login, redirectUri, challenge, state, nonce });
  const pending: z.infer<typeof pendingZ> = {
    ...start,
    core,
    provider: login.provider,
    verifier,
    nonce,
    state,
    redirectUri,
  };
  sessionStorage.setItem(PENDING_KEY, JSON.stringify(pending));
  window.location.assign(url);
};

/**
 * Starts a login through a provider from the browser Console: saves the verifier for
 * the page load that follows, then leaves for the provider's login page. The provider
 * redirects back to the Console's own origin.
 * @param link - For a redirect that links an account to the logged-in user: the user's
 * key, and the Settings section that the return shows again. A redirect with no link
 * is a login.
 * @throws {Error} when the browser cannot create the PKCE pair or save the login.
 */
export const beginBrowserLogin = async (
  core: string,
  login: auth.OIDCLogin,
  link?: { subject: string; section?: string },
): Promise<void> =>
  await leaveForProvider(core, login, {
    purpose: link == null ? "login" : "link",
    subject: link?.subject,
    section: link?.section,
  });

/**
 * Starts redeeming an invite from the browser Console, as
 * {@link beginBrowserLogin} starts a login. The invite code stays in session storage
 * and never reaches a URL.
 * @throws {Error} when the browser cannot create the PKCE pair or save the login.
 */
export const beginBrowserInvite = async (
  core: string,
  login: auth.OIDCLogin,
  invite: string,
): Promise<void> => await leaveForProvider(core, login, { purpose: "invite", invite });

/** A browser login that returned from its provider. */
export interface CompletedLogin {
  purpose: Purpose;
  /** The key of the user who started a link. */
  subject?: string;
  /** The code of the invite to redeem. */
  invite?: string;
  /** The key of the Core the login is for. */
  core: string;
  credentials: auth.OIDCCredentials;
}

// A saved login that is not valid, such as one from an older Console, reads as none.
const parsePending = (raw: string): z.infer<typeof pendingZ> | undefined => {
  try {
    return pendingZ.parse(JSON.parse(raw));
  } catch {
    return undefined;
  }
};

const readPending = (): z.infer<typeof pendingZ> | undefined => {
  const raw = sessionStorage.getItem(PENDING_KEY);
  return raw == null ? undefined : parsePending(raw);
};

/**
 * @returns the purpose of the browser login in progress, if any. A saved login that is
 * not valid has no purpose.
 */
export const pendingPurpose = (): Purpose | undefined => readPending()?.purpose;

// the provider adds a code or an error to the address it redirects to
const returned = (): boolean => {
  const params = new URLSearchParams(window.location.search);
  return params.has("code") || params.has("error");
};

/**
 * Reports whether the page loaded from a provider's redirect for a browser link, which
 * starts from Settings.
 */
export const isLinkReturn = (): boolean =>
  returned() && readPending()?.purpose === "link";

/**
 * @returns the Settings section that a browser link started from, when the page is
 * that link's return and a section was selected.
 */
export const pendingSection = (): string | undefined =>
  returned() ? readPending()?.section : undefined;

/**
 * Finishes a browser login on the page load the provider redirected to. Removes the
 * code from the address bar either way. Resolves undefined when the page did not come
 * back from a login, and then clears a saved login that is not valid.
 * @throws {UnfinishedLoginError} when the person cancelled or the provider refused.
 * @throws {RefusedLoginError} when the provider returned another error.
 * @throws {Error} when the redirect belongs to another login, or the saved login is not
 * valid.
 */
export const completeBrowserLogin = (): CompletedLogin | undefined => {
  const raw = sessionStorage.getItem(PENDING_KEY);
  if (raw == null) return undefined;
  const pending = parsePending(raw);
  if (!returned()) {
    if (pending == null) sessionStorage.removeItem(PENDING_KEY);
    return undefined;
  }
  const { search } = window.location;
  sessionStorage.removeItem(PENDING_KEY);
  window.history.replaceState(null, "", window.location.pathname);
  if (pending == null)
    throw new Error("The saved provider login is not valid. Please log in again.");
  const code = parseCallback(search, pending.state);
  return {
    purpose: pending.purpose,
    subject: pending.subject,
    invite: pending.invite,
    core: pending.core,
    credentials: {
      provider: pending.provider,
      code,
      verifier: pending.verifier,
      nonce: pending.nonce,
      redirectUri: pending.redirectUri,
    },
  };
};
