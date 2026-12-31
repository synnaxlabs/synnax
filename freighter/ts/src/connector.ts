// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { runtime } from "@synnaxlabs/x";
import type { BodyInit } from "undici";

/** The request fields a transport sends with. */
export interface FetchInit {
  method: string;
  body?: Uint8Array<ArrayBuffer> | ReadableStream<Uint8Array> | Blob;
  headers: Record<string, string>;
  signal?: AbortSignal;
  duplex?: "half";
  /** "no-cors" lets a browser send a request whose response has no CORS headers. */
  mode?: "cors" | "no-cors";
  /** "manual" returns a redirect instead of following it. */
  redirect?: "follow" | "manual";
}

/** The response fields a transport reads. */
export interface FetchResponse {
  readonly ok: boolean;
  readonly status: number;
  readonly statusText: string;
  arrayBuffer: () => Promise<ArrayBuffer>;
  readonly body: ReadableStream<Uint8Array> | null;
  /** The Fetch response type, such as "opaqueredirect" for a manual redirect. */
  readonly type?: string;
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
   * Why the connector offers none of the ML-KEM-1024 key exchange groups that a Core in
   * cnsa2 mode accepts, and what to do. A refused handshake throws a KeyExchangeRefused
   * that ends with it.
   */
  missingGroups?: string;
  /**
   * True when a proxy can open the connections to the target. A client then sends no
   * request to find why a connection failed, and does not read a certificate error as
   * one of the target.
   */
  proxied?: boolean;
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
const globalConnector = (): Connector => ({
  proxied: runtimeProxied(),
  fetch: async (target, init) => await fetch(target, init),
  dial: async (url, headers) =>
    runtime.usesNodeNetwork()
      ? openWithOptions(url, { headers })
      : new WebSocket(url, subprotocols(headers.Authorization)),
});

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
  const [major = 0, minor = 0] = openssl.split(".").map(Number);
  return major > 3 || (major === 3 && minor >= 5);
};

const missingGroups = (): string | undefined => {
  const { openssl } = process.versions;
  if (hasMLKEM(openssl)) return undefined;
  return (
    `This Node.js links OpenSSL ${openssl}, which has no ML-KEM groups. Use a ` +
    "Node.js that links OpenSSL 3.5 or later, such as Node.js 22.20.0 or 24.5.0"
  );
};

// The type of the supported_groups extension of a ClientHello.
const SUPPORTED_GROUPS = 10;

// Returns the supported_groups extension of the ClientHello that a context with the
// ecdhCurve sends, as hex. Throws when the context sends no ClientHello.
const offeredGroups = async (ecdhCurve?: string): Promise<string> => {
  const { connect, createSecureContext } = process.getBuiltinModule("node:tls");
  const { Duplex } = process.getBuiltinModule("node:stream");
  const secureContext = createSecureContext(ecdhCurve == null ? {} : { ecdhCurve });
  // The socket keeps the first write, the ClientHello, and then closes.
  const hello = await new Promise<Buffer>((resolve, reject) => {
    const socket = new Duplex({
      read: () => {},
      write: (chunk: Buffer, _, done) => {
        resolve(chunk);
        done();
        socket.destroy();
      },
    });
    connect({ socket, secureContext, servername: "localhost" }).on("error", reject);
  });
  // Skips the record and handshake headers, the version, the random, the session ID,
  // the cipher suites, and the compression methods.
  let i = 5 + 4 + 2 + 32;
  i += 1 + hello.readUInt8(i);
  i += 2 + hello.readUInt16BE(i);
  i += 1 + hello.readUInt8(i);
  const end = i + 2 + hello.readUInt16BE(i);
  i += 2;
  while (i < end) {
    const size = hello.readUInt16BE(i + 2);
    if (hello.readUInt16BE(i) === SUPPORTED_GROUPS)
      return hello.subarray(i + 4, i + 4 + size).toString("hex");
    i += 4 + size;
  }
  return "";
};

// Returns the groups that the connector offers, or undefined to keep the groups of
// the runtime: those of an OpenSSL before 3.5, of tls.DEFAULT_ECDH_CURVE, or of an
// OpenSSL configuration.
const ecdhCurve = async (): Promise<string | undefined> => {
  const { DEFAULT_ECDH_CURVE } = process.getBuiltinModule("node:tls");
  if (DEFAULT_ECDH_CURVE !== "auto" || !hasMLKEM(process.versions.openssl))
    return undefined;
  // A failed probe keeps the runtime's groups, so the connection reports the cause.
  try {
    const [configured, builtin] = await Promise.all([
      offeredGroups(),
      offeredGroups("DEFAULT"),
    ]);
    return configured === builtin ? OPENSSL_GROUPS : undefined;
  } catch {
    return undefined;
  }
};

// A CA list in the TLS options makes Node parse every CA again for each connection,
// so the connector builds each context once.
const secureContext = (ca: string | undefined, groups: string | undefined) => {
  const { createSecureContext } = process.getBuiltinModule("node:tls");
  return {
    secureContext: createSecureContext({ ca: trustedCAs(ca), ecdhCurve: groups }),
  };
};

const loadUndici = async (ca?: string) => {
  const { EnvHttpProxyAgent, fetch, WebSocket } = await import("undici");
  // The agent uses connect for a direct connection, requestTls for the Core through a
  // proxy, and proxyTls for an HTTPS proxy. The CA certificate signs the Core, not the
  // proxy.
  const groups = await ecdhCurve();
  const tls = secureContext(ca, groups);
  const dispatcher = new EnvHttpProxyAgent({
    connect: tls,
    requestTls: tls,
    proxyTls: ca == null ? tls : secureContext(undefined, groups),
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
const proxyVariables = (
  env: (name: string) => string | undefined = (name) => process.env[name],
): Array<[string, string]> =>
  PROXY_VARIABLES.flatMap(([lower, upper]): Array<[string, string]> => {
    const name = env(lower) == null ? upper : lower;
    const value = env(name);
    return value == null || value === "" ? [] : [[name, value]];
  });

// Bun and Deno send connections through the proxy that a proxy variable names. NO_PROXY
// can exempt the target, but a proxy is possible.
const runtimeProxied = (): boolean => {
  const deno: unknown = Reflect.get(globalThis, "Deno");
  if (typeof deno !== "object" || deno === null)
    return "Bun" in globalThis && proxyVariables().length > 0;
  const env: unknown = Reflect.get(deno, "env");
  if (typeof env !== "object" || env === null) return true;
  const get: unknown = Reflect.get(env, "get");
  if (typeof get !== "function") return true;
  try {
    const read = (name: string): string | undefined => {
      const value: unknown = Reflect.apply(get, env, [name]);
      return typeof value === "string" ? value : undefined;
    };
    return proxyVariables(read).length > 0;
  } catch {
    // Without the env permission, Deno throws, and a proxy is possible.
    return true;
  }
};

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
    // NO_PROXY can exempt the target, but a proxy is possible.
    proxied: proxyVariables().length > 0,
    ready: async () => {
      await undici;
    },
    missingGroups: missingGroups(),
    fetch: async (target, { body, ...init }) => {
      const { fetch, dispatcher } = await load();
      const res = await fetch(target, {
        ...init,
        // Undici sends the length of a Blob, which a large upload needs. Its types want
        // the Blob of node:buffer, which the global Blob of Node is.
        body: body as BodyInit,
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
    proxied: runtimeProxied(),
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
    proxied: runtimeProxied(),
    fetch: async (target, init) => {
      const req: RequestInit & { client: unknown } = { ...init, client };
      return await fetch(target, req);
    },
    dial: async (url, headers) => {
      // Deno before 2.5.1 ignores the client option, so it never reads the getter.
      let supported = false as boolean;
      const ws = openWithOptions(url, {
        headers,
        get client() {
          supported = true;
          return client;
        },
      });
      if (supported) return ws;
      ws.close();
      throw new Error("A stream with a CA certificate needs Deno 2.5.1 or later");
    },
  };
};

// Node's global fetch reads neither the proxy variables nor the system certificates.
// Bun and Deno read the proxy variables themselves.
const isNode = (): boolean =>
  runtime.usesNodeNetwork() && !("Bun" in globalThis) && !("Deno" in globalThis);

/**
 * Returns the connector a client uses when it is given none. Outside Node, the
 * connector uses the runtime's global fetch and WebSocket. In Node, the connector
 * trusts the operating system certificate store and Node's default certificates, and
 * sends connections through the proxy that HTTP_PROXY or HTTPS_PROXY names, except to
 * the hosts in NO_PROXY. In Node with OpenSSL 3.5 or later and in Bun, the connector
 * also offers the ML-KEM-1024 key exchange groups that a Core in cnsa2 mode accepts.
 * In Node with an older OpenSSL, a request that such a Core refuses throws a
 * KeyExchangeRefused that names the cause.
 * @throws {Error} in Node, if a proxy variable is not an http or https URL.
 */
export const defaultConnector = (): Connector => {
  if (isNode()) return nodeConnector();
  if ("Bun" in globalThis) return bunConnector();
  return globalConnector();
};

/**
 * Returns a connector that trusts the CA certificate. In Node and Bun, it trusts no
 * other certificate, and it offers the key exchange groups of
 * {@link defaultConnector}. In Node, the connector uses the proxy that HTTP_PROXY,
 * HTTPS_PROXY, and NO_PROXY name. In Deno, the connector also trusts Deno's default
 * certificates, and its dial throws before Deno 2.5.1. When the target does not offer
 * HTTP/2, a Deno WebSocket reports an untrusted certificate as another TLS error.
 * @param caCert - The PEM text of the CA certificate.
 * @throws {Error} in a browser or another page, such as an Electron renderer, which
 * trusts only the operating system or browser certificate store.
 * @throws {Error} in Node, if a proxy variable is not an http or https URL.
 */
export const trustCA = (caCert: string): Connector => {
  const deno: unknown = Reflect.get(globalThis, "Deno");
  if (typeof deno === "object" && deno !== null) return denoConnector(deno, caCert);
  if ("Bun" in globalThis) return bunConnector(caCert);
  if (runtime.usesNodeNetwork()) return nodeConnector(caCert);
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
    proxied: true,
    fetch: async (target, init) =>
      await connector.fetch(rewrite(target, base.protocol), init),
    dial: async (url, headers) =>
      await connector.dial(rewrite(url, wsProtocol), headers),
  };
};
