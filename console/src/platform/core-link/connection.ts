// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AuthError,
  type certificate,
  DisconnectedError,
  InvalidCredentialsError,
  type link,
  Synnax,
  type SynnaxParams,
  Timeout,
  tls,
  Unreachable,
} from "@synnaxlabs/client";
import {
  type breaker,
  errors,
  net,
  sync,
  TimeSpan,
  TimeStamp,
  url,
} from "@synnaxlabs/x";
import * as z from "zod";

import { Core } from "@/platform/core";
import { dial, NameError, pair, retrieveName } from "@/platform/core-link/pair";
import { Trust } from "@/platform/trust";
import { Session } from "@/session";

/** The port of a Core whose address has none. */
export const DEFAULT_PORT = 9090;

/** A link belongs to no Driver, so its secret and certificate are stored ones. */
export const NO_RACK = 0;

/** A person waits for the login, so a wrong address fails in under two seconds. */
const LOGIN_RETRY: breaker.Config = { baseInterval: TimeSpan.milliseconds(200) };

/** Outside the network of a Core, a login gets no answer at all, not a refusal. */
const LOGIN_LIMIT = TimeSpan.seconds(10);

export const loginZ = z.discriminatedUnion("type", [
  // The session that this Console saved for the other Core.
  z.object({ type: z.literal("saved") }),
  z.object({
    type: z.literal("password"),
    username: z.string().min(1, "Username is required"),
    password: z.string().min(1, "Password is required"),
  }),
  z.object({
    type: z.literal("api_key"),
    secret: z.string().min(1, "API key is required"),
  }),
]);

export type Login = z.infer<typeof loginZ>;

export type LoginType = Login["type"];

/** A login that opens a client of the other Core. */
export type ClientLogin = Exclude<Login, { type: "api_key" }>;

export const formZ = z.object({
  /** The name of the link. An empty one takes the name of the other Core. */
  name: z.string(),
  address: net.addressZ,
  transport: tls.transportZ,
  login: loginZ,
  /** The name of this Core, which its user on the other Core gets. */
  hereName: z.string().trim().min(1, "Name is required"),
  viewable: z.boolean(),
});

export interface Values extends z.infer<typeof formZ> {}

export const ZERO_LOGINS: { [K in LoginType]: Extract<Login, { type: K }> } = {
  saved: { type: "saved" },
  password: { type: "password", username: "", password: "" },
  api_key: { type: "api_key", secret: "" },
};

/**
 * Returns the Core of this Console at an address, or undefined when it has none. A
 * session that a Core opened over TLS never goes out in plain text.
 */
export const findKnown = (
  cores: Session.Core.Core[],
  { address, transport }: Pick<Values, "address" | "transport">,
): Session.Core.Core | undefined =>
  cores.find(
    ({ host, port, insecure }) =>
      host.toLowerCase() === address.host.toLowerCase() &&
      port === (address.port ?? DEFAULT_PORT) &&
      insecure === (transport.type === "plaintext"),
  );

/** Returns the fingerprint of the CA certificate, or undefined if it is unreadable. */
const retrieveFingerprint = async (
  here: Synnax,
  key: certificate.Key,
): Promise<string | undefined> => {
  try {
    return (await here.certificates.retrieve({ key })).details?.sha256;
  } catch (error) {
    // The operating system can still trust the other Core.
    console.warn("Failed to read the chosen CA certificate", error);
    return undefined;
  }
};

/**
 * Returns what a client of this Console needs to reach the Core at the address of the
 * values. The Console trusts the CA certificate that the values choose only when that
 * Core sends it. Without that, the operating system decides.
 */
export const retrieveReachParams = async (
  here: Synnax,
  { address, transport }: Pick<Values, "address" | "transport">,
  known?: Session.Core.Core,
): Promise<Session.Core.ReachParams> => {
  const reach: Session.Core.Reach = {
    host: address.host,
    port: address.port ?? DEFAULT_PORT,
    insecure: transport.type === "plaintext",
    ca: known?.ca,
    cnsa2: known?.cnsa2,
  };
  if (
    Session.Runtime.ENGINE === "tauri" &&
    reach.ca == null &&
    transport.type === "tls" &&
    transport.serverTrust.type === "certificate_authority" &&
    transport.serverTrust.certificate !== ""
  ) {
    const ca = await retrieveFingerprint(here, transport.serverTrust.certificate);
    if (ca != null) {
      const chosen = { ...reach, ca };
      const read = await Trust.retrieve(chosen);
      if (read?.state === "trusted") return Session.Core.reachParamsOf(chosen);
    }
  }
  return Session.Core.reachParamsOf(reach);
};

/** Says why a login to the Core at the address failed, and what the person can do. */
const explainLoginFailure = (
  error: unknown,
  { type }: ClientLogin,
  { host, port = DEFAULT_PORT }: net.Address,
  otherwise: string,
): Error => {
  const cause = errors.fromUnknown(error);
  if (Unreachable.matches(error) || Timeout.matches(error))
    return new Error(
      `This Console cannot reach a Core at ${url.formatAddress(host, port)}. ${otherwise}`,
      { cause },
    );
  if (type === "saved" && AuthError.matches(error))
    return new Error("The saved login ended. Log in with a password.", { cause });
  if (InvalidCredentialsError.matches(error))
    return new Error("Incorrect username or password.", { cause });
  return cause;
};

const loginParamsOf = async (
  here: Synnax,
  values: Pick<Values, "address" | "transport">,
  login: ClientLogin,
  known: Session.Core.Core | undefined,
): Promise<SynnaxParams> => {
  if (login.type === "saved") {
    const params = known == null ? undefined : await Core.retrieveSavedParams(known);
    if (params == null)
      throw new Error("This Console has no saved login. Log in with a password.");
    return params;
  }
  return {
    ...(await retrieveReachParams(here, values, known)),
    username: login.username,
    password: login.password,
  };
};

export interface WithLoginParams extends Pick<Values, "address" | "transport"> {
  here: Synnax;
  login: ClientLogin;
  /** The Core of this Console at the address, if any. */
  known?: Session.Core.Core;
  /** What the person can do when this Console cannot reach the other Core. */
  otherwise: string;
}

/**
 * Logs in to the Core at an address directly, never through this one, and ends the
 * login after use.
 * @param act - Gets a client of that Core, and its name unless nobody named it.
 * @throws {Error} with a message for the person if the login fails.
 */
export const withLogin = async <T>(
  { here, login, known, otherwise, ...reach }: WithLoginParams,
  act: (there: Synnax, thereName: string | undefined) => Promise<T>,
): Promise<T> => {
  const started = TimeStamp.now();
  // The read of the certificate and the login share one limit.
  const limit = async <R>(step: Promise<R>): Promise<R> => {
    try {
      return await sync.withTimeout(
        step,
        LOGIN_LIMIT.sub(TimeStamp.since(started)),
        () => new Timeout(`no answer within ${LOGIN_LIMIT.toString()}`),
      );
    } catch (e) {
      throw explainLoginFailure(e, login, reach.address, otherwise);
    }
  };
  const there = new Synnax({
    ...(await limit(loginParamsOf(here, reach, login, known))),
    retry: LOGIN_RETRY,
  });
  let isLoggedIn = false;
  try {
    const thereName = await limit(retrieveName(there));
    isLoggedIn = true;
    return await act(there, thereName);
  } finally {
    const closed = there.close();
    // A client that got no answer closes only once its request ends, in up to a minute.
    if (isLoggedIn) await closed;
    else closed.catch(console.error);
  }
};

export interface ConnectParams {
  /** The client of this Core, or null while the Console has none. */
  here: Synnax | null;
  values: Values;
  /** The Core of this Console at the address, if any. */
  known?: Session.Core.Core;
  /** Whether the person saw that the other Core has no name and takes the link's. */
  namesThere: boolean;
}

/**
 * Links this Core to the one that the values name. With a password or a saved login, it
 * logs in to that Core directly, never through this one, and ends the login that it
 * opened.
 * @throws {NameError} if the name of the link does not fit.
 * @throws {Error} with a message for the person, and with nothing made on a Core.
 */
export const connect = async ({
  here,
  values,
  known,
  namesThere,
}: ConnectParams): Promise<link.Link> => {
  if (here == null) throw new DisconnectedError();
  const { address, transport, login, viewable } = values;
  const name = values.name.trim();
  const hereName = values.hereName.trim();
  if (login.type === "api_key")
    return await dial({
      here,
      hereName,
      name: name === "" ? address.host : name,
      address,
      transport,
      secret: login.secret,
    });
  return await withLogin(
    {
      here,
      address,
      transport,
      login,
      known,
      otherwise: "If this Core can reach it, log in with an API key.",
    },
    async (there, thereName) => {
      if (viewable && thereName == null) {
        if (name === "") throw new NameError("Enter a name. The other Core has none.");
        if (!namesThere)
          throw new NameError(
            "The other Core has no name yet. Link again to give it this one.",
          );
      }
      return await pair({
        here,
        there,
        hereName,
        name: name === "" ? (thereName ?? address.host) : name,
        address,
        transport,
        viewable,
      });
    },
  );
};
