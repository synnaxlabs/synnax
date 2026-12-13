// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { runtime } from "@synnaxlabs/x";

/** The request fields a transport sends with. */
export interface FetchInit {
  method: string;
  body: Uint8Array<ArrayBuffer> | ReadableStream<Uint8Array> | Blob;
  headers: Record<string, string>;
  signal?: AbortSignal;
  duplex?: "half";
}

/** The response fields a transport reads. */
export interface FetchResponse {
  readonly ok: boolean;
  readonly status: number;
  readonly statusText: string;
  arrayBuffer: () => Promise<ArrayBuffer>;
  readonly body: ReadableStream<Uint8Array> | null;
}

/** Sends an HTTP request, like the global fetch. */
export type Fetch = (target: string, init: FetchInit) => Promise<FetchResponse>;

// TypeScript compares the event both ways, so the DOM and undici WebSockets both fit.
type Listener<E> = { bivarianceHack(ev: E): void }["bivarianceHack"];

/** The WebSocket members a stream uses. */
export interface Socket {
  binaryType: string;
  readonly bufferedAmount: number;
  readonly readyState: number;
  send: (data: Uint8Array<ArrayBuffer>) => void;
  close: () => void;
  onopen: Listener<unknown> | null;
  onmessage: Listener<{ data: ArrayBuffer | string }> | null;
  onclose: Listener<{ code: number }> | null;
  onerror: Listener<object> | null;
}

/**
 * Opens a WebSocket to the URL and sends the headers with the upgrade request. A dial
 * that cannot send headers sends the Authorization header as the {@link subprotocols}.
 */
export type Dial = (url: string, headers: Record<string, string>) => Promise<Socket>;

/** The functions a transport opens its connections with. */
export interface Connector {
  fetch: Fetch;
  dial: Dial;
  /**
   * Resolves when the connector is set up. A client starts the timeout of a request
   * after it, so the setup does not count against the timeout.
   * @throws {Error} if the setup fails.
   */
  ready?: () => Promise<void>;
  /**
   * Returns a likely cause of a failed request and what to do, or undefined. The
   * Unreachable of the request ends with it.
   */
  hint?: (err: unknown) => string | undefined;
}

// Node, Bun, and Deno take a headers option that the DOM types do not have.
const openWithOptions = (url: string, options: object): Socket => {
  const ws: unknown = Reflect.construct(WebSocket, [url, options]);
  if (!(ws instanceof WebSocket)) throw new Error("WebSocket did not construct");
  return ws;
};

const SUBPROTOCOL = "synnax.v1";
const TOKEN_SUBPROTOCOL_PREFIX = "synnax.token.";
const BEARER_PREFIX = "Bearer ";

/**
 * Returns the WebSocket subprotocols that carry the Authorization header to the Core.
 * @param authorization - The Authorization header value, or undefined for none.
 * @throws {Error} if the authorization is not a Bearer token.
 */
export const subprotocols = (authorization?: string): string[] => {
  if (authorization == null) return [];
  if (!authorization.startsWith(BEARER_PREFIX))
    throw new Error("WebSocket authorization must be a Bearer token");
  // A session token or API key holds only base64url characters, which a subprotocol
  // allows.
  const token = authorization.slice(BEARER_PREFIX.length);
  return [SUBPROTOCOL, `${TOKEN_SUBPROTOCOL_PREFIX}${token}`];
};

// A DOM WebSocket cannot send headers, so it sends only the Authorization header, as a
// subprotocol.
const GLOBAL_CONNECTOR: Connector = {
  fetch: async (target, init) => await fetch(target, init),
  // An Electron renderer or jsdom page sets process.versions.node but has a DOM
  // WebSocket.
  dial: async (url, headers) =>
    runtime.RUNTIME === "node" && typeof document === "undefined"
      ? openWithOptions(url, { headers })
      : new WebSocket(url, subprotocols(headers.Authorization)),
};

// A CA list replaces Node's defaults, so the list without a CA holds them.
const trustedCAs = (ca?: string): string[] => {
  if (ca != null) return [ca];
  // webpack cannot build a node: import for a browser, but it skips getBuiltinModule.
  const { getCACertificates } = process.getBuiltinModule("node:tls");
  // On Linux, the system certificates are the OpenSSL store.
  return [...getCACertificates("default"), ...getCACertificates("system")];
};

// The OpenSSL defaults, then the ML-KEM-1024 groups that a Core in cnsa2 mode accepts.
// The defaults keep their order and key shares, so only a cnsa2 Core adds a round trip.
const OPENSSL_GROUPS = "DEFAULT:?SecP384r1MLKEM1024:?MLKEM1024";

// OpenSSL 3.5 added the ML-KEM groups and the DEFAULT group list.
const hasMLKEM = (openssl: string): boolean => {
  const [major, minor] = openssl.split(".").map(Number);
  return major > 3 || (major === 3 && minor >= 5);
};

// OpenSSL 3.0 and 3.1 name the alert SSLV3, and later releases name it SSL/TLS.
const HANDSHAKE_FAILURE_CODES = new Set([
  "ERR_SSL_SSLV3_ALERT_HANDSHAKE_FAILURE",
  "ERR_SSL_SSL/TLS_ALERT_HANDSHAKE_FAILURE",
]);

const isHandshakeFailure = (err: unknown): boolean => {
  if (typeof err !== "object" || err === null) return false;
  if (
    "code" in err &&
    typeof err.code === "string" &&
    HANDSHAKE_FAILURE_CODES.has(err.code)
  )
    return true;
  return "cause" in err && isHandshakeFailure(err.cause);
};

// A Core in cnsa2 mode refuses the handshake of a Node whose OpenSSL has no ML-KEM.
const cnsa2Hint = (): Connector["hint"] => {
  const { openssl } = process.versions;
  if (hasMLKEM(openssl)) return undefined;
  const hint =
    "The Core may accept only the CNSA 2.0 key exchange groups SecP384r1MLKEM1024 " +
    `and MLKEM1024, and this Node.js links OpenSSL ${openssl}, which has no ML-KEM ` +
    "groups. Use a Node.js that links OpenSSL 3.5 or later, such as Node.js 22.20.0 " +
    "or 24.5.0";
  return (err) => (isHandshakeFailure(err) ? hint : undefined);
};

// The connector keeps groups that the user set in tls.DEFAULT_ECDH_CURVE.
const ecdhCurve = (): string | undefined => {
  const { DEFAULT_ECDH_CURVE } = process.getBuiltinModule("node:tls");
  if (DEFAULT_ECDH_CURVE !== "auto" || !hasMLKEM(process.versions.openssl))
    return undefined;
  return OPENSSL_GROUPS;
};

// A CA list in the TLS options makes Node parse every CA again for each connection,
// so the connector builds each context once.
const secureContext = (ca?: string) => {
  const { createSecureContext } = process.getBuiltinModule("node:tls");
  return {
    secureContext: createSecureContext({ ca: trustedCAs(ca), ecdhCurve: ecdhCurve() }),
  };
};

const loadUndici = async (ca?: string) => {
  const { EnvHttpProxyAgent, fetch, WebSocket } = await import("undici");
  // The agent uses connect for a direct connection, requestTls for the Core through a
  // proxy, and proxyTls for an HTTPS proxy. The CA certificate signs the Core, not the
  // proxy.
  const tls = secureContext(ca);
  const dispatcher = new EnvHttpProxyAgent({
    connect: tls,
    requestTls: tls,
    proxyTls: ca == null ? tls : secureContext(),
    // Undici's WebSocket over HTTP/2 is experimental.
    allowH2: false,
    // A proxy forwards a plain HTTP request without a tunnel, and many proxies do not
    // forward a WebSocket upgrade.
    proxyTunnel: true,
  });
  return { fetch, WebSocket, dispatcher };
};

const PROXY_VARIABLES: Array<[string, string]> = [
  ["http_proxy", "HTTP_PROXY"],
  ["https_proxy", "HTTPS_PROXY"],
];

// Undici reads the lowercase name first, and an empty value sets no proxy.
const proxyVariables = (): Array<[string, string]> =>
  PROXY_VARIABLES.flatMap(([lower, upper]): Array<[string, string]> => {
    const name = process.env[lower] == null ? upper : lower;
    const value = process.env[name];
    return value == null || value === "" ? [] : [[name, value]];
  });

// URL reads the host of "host:port" as a scheme, so the protocol must be checked.
const isProxyURL = (value: string): boolean =>
  URL.canParse(value) && ["http:", "https:"].includes(new URL(value).protocol);

const nodeConnector = (ca?: string): Connector => {
  // Undici throws for an invalid proxy URL only at the first connection, and without
  // the name of the variable.
  for (const [name, value] of proxyVariables())
    if (!isProxyURL(value))
      throw new Error(`${name} is not a valid proxy URL: "${value}"`);
  // Node's built-in fetch and WebSocket reject an Agent from the undici package, so
  // the connections use the package's own fetch and WebSocket. The setup starts now,
  // so the first request does not wait for it.
  const undici = loadUndici(ca);
  // ready, fetch, and dial report a failed setup. This marks the rejection handled.
  undici.catch(() => {});
  const load = async () => await undici;
  return {
    ready: async () => {
      await undici;
    },
    hint: cnsa2Hint(),
    fetch: async (target, { body, ...init }) => {
      const { fetch, dispatcher } = await load();
      const res = await fetch(target, {
        ...init,
        body: body instanceof Blob ? body.stream() : body,
        dispatcher,
      });
      return {
        ok: res.ok,
        status: res.status,
        statusText: res.statusText,
        arrayBuffer: async () => await res.arrayBuffer(),
        // Undici's body is the global ReadableStream. The check narrows its type.
        body: res.body instanceof ReadableStream ? res.body : null,
      };
    },
    dial: async (url, headers) => {
      const { WebSocket, dispatcher } = await load();
      return new WebSocket(url, { dispatcher, headers });
    },
  };
};

// The BoringSSL of Bun has no SecP384r1MLKEM1024. These are the Bun defaults, then
// MLKEM1024, which a Core in cnsa2 mode also accepts.
const BUN_GROUPS = "X25519MLKEM768:X25519:P-256:P-384:MLKEM1024";

// A Bun whose BoringSSL lacks a group rejects the whole list, so it keeps its defaults.
const bunGroups = (): { ecdhCurve?: string } => {
  const { createSecureContext } = process.getBuiltinModule("node:tls");
  try {
    createSecureContext({ ecdhCurve: BUN_GROUPS });
    return { ecdhCurve: BUN_GROUPS };
  } catch {
    return {};
  }
};

const bunConnector = (ca?: string): Connector => {
  const tls = { ...bunGroups(), ...(ca == null ? {} : { ca: [ca] }) };
  return {
    fetch: async (target, init) => {
      const req: RequestInit & { tls: object } = { ...init, tls };
      return await fetch(target, req);
    },
    dial: async (url, headers) => openWithOptions(url, { headers, tls }),
  };
};

const denoConnector = (deno: object, ca: string): Connector => {
  const createHttpClient: unknown = Reflect.get(deno, "createHttpClient");
  if (typeof createHttpClient !== "function")
    throw new Error("Deno.createHttpClient is not available");
  const client: unknown = Reflect.apply(createHttpClient, deno, [{ caCerts: [ca] }]);
  return {
    fetch: async (target, init) => {
      const req: RequestInit & { client: unknown } = { ...init, client };
      return await fetch(target, req);
    },
    dial: async () => {
      throw new Error(
        "Deno cannot trust a CA certificate for one WebSocket. Run Deno with " +
          "--cert <file>, or set DENO_CERT to the CA certificate file.",
      );
    },
  };
};

// Node's global fetch reads neither the proxy variables nor the system certificates.
// Bun and Deno read the proxy variables themselves.
const isNode = (): boolean =>
  runtime.RUNTIME === "node" &&
  typeof document === "undefined" &&
  !("Bun" in globalThis) &&
  !("Deno" in globalThis);

/**
 * Returns the connector a client uses when it is given none. Outside Node, the
 * connector uses the runtime's global fetch and WebSocket. In Node, the connector
 * trusts the operating system certificate store and Node's default certificates, and
 * sends connections through the proxy that HTTP_PROXY or HTTPS_PROXY names, except to
 * the hosts in NO_PROXY. In Node with OpenSSL 3.5 or later and in Bun, the connector
 * also offers the ML-KEM-1024 key exchange groups that a Core in cnsa2 mode accepts.
 * In Node with an older OpenSSL, a request that such a Core refuses throws an
 * Unreachable that names the cause.
 * @throws {Error} in Node, if a proxy variable is not an http or https URL.
 */
export const defaultConnector = (): Connector => {
  if (isNode()) return nodeConnector();
  if ("Bun" in globalThis) return bunConnector();
  return GLOBAL_CONNECTOR;
};

/**
 * Returns a connector that trusts the CA certificate. In Node and Bun, it trusts no
 * other certificate, and it offers the key exchange groups of
 * {@link defaultConnector}. In Node, the connector uses the proxy that HTTP_PROXY,
 * HTTPS_PROXY, and NO_PROXY name. In Deno, the connector also trusts Deno's default
 * certificates, and its dial throws, because a Deno WebSocket cannot trust a CA
 * certificate of its own.
 * @param caCert - The PEM text of the CA certificate.
 * @throws {Error} in a browser, which trusts only the operating system or browser
 * certificate store.
 * @throws {Error} in Node, if a proxy variable is not an http or https URL.
 */
export const trustCA = (caCert: string): Connector => {
  const deno: unknown = Reflect.get(globalThis, "Deno");
  if (typeof deno === "object" && deno !== null) return denoConnector(deno, caCert);
  if ("Bun" in globalThis) return bunConnector(caCert);
  if (typeof process !== "undefined" && process.versions?.node != null)
    return nodeConnector(caCert);
  throw new Error(
    "A browser cannot trust a CA certificate for one client. Add the CA " +
      "certificate to the operating system or browser certificate store.",
  );
};

const DEFAULT_PORTS: Record<string, string> = {
  "http:": "80",
  "https:": "443",
  "ws:": "80",
  "wss:": "443",
};

/**
 * Returns a connector that sends each request and stream through a TLS proxy, which
 * opens the TLS connection to the target and checks its certificate. A request to
 * https://host:port/path goes to <proxy>/host/port/path, and a stream to
 * wss://host:port/path goes to the same path over ws or wss.
 * @param proxy - The base URL of the proxy, such as http://127.0.0.1:5000/secret.
 * @param connector - Reaches the proxy. Defaults to {@link defaultConnector}.
 * @throws {Error} if proxy is not an http or https URL.
 */
export const viaTLSProxy = (
  proxy: string,
  connector: Connector = defaultConnector(),
): Connector => {
  if (!isProxyURL(proxy)) throw new Error(`"${proxy}" is not a valid TLS proxy URL`);
  const base = new URL(proxy);
  const prefix = `${base.host}${base.pathname.replace(/\/$/, "")}`;
  const rewrite = (target: string, protocol: string): string => {
    const { hostname, port, protocol: from, pathname, search } = new URL(target);
    const p = port === "" ? DEFAULT_PORTS[from] : port;
    return `${protocol}//${prefix}/${encodeURIComponent(hostname)}/${p}${pathname}${search}`;
  };
  const wsProtocol = base.protocol === "https:" ? "wss:" : "ws:";
  return {
    ready: connector.ready,
    fetch: async (target, init) =>
      await connector.fetch(rewrite(target, base.protocol), init),
    dial: async (url, headers) =>
      await connector.dial(rewrite(url, wsProtocol), headers),
  };
};
