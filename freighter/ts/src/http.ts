// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  binary,
  type CrudeTimeSpan,
  errors,
  runtime,
  TimeSpan,
  url,
} from "@synnaxlabs/x";
import type { z } from "zod";

import {
  type Connector,
  defaultConnector,
  type FetchInit,
  type FetchResponse,
} from "@/connector";
import {
  asTLSFailure,
  HTTPStatusError,
  NoTLS,
  ReceiveOverflow,
  registerErrors,
  RequestTooLarge,
  RequiresTLS,
  Timeout,
  Unreachable,
  UntrustedCertificate,
} from "@/errors";
import type { FileEncoding, FileOptions, FileTransport, UploadBody } from "@/file";
import { type Context, MiddlewareCollector } from "@/middleware";
import type { UnaryClient } from "@/unary";

export const CONTENT_TYPE_HEADER_KEY = "Content-Type";
const ACCEPT_HEADER_KEY = "Accept";

/**
 * The prefix Freighter servers require on query-string parameters that should be
 * exposed to handlers as request params. Unprefixed query parameters are ignored so
 * arbitrary query strings never leak into the request context.
 */
export const FREIGHTER_METADATA_PREFIX = "freighterctx";

const ENCODING_CONTENT_TYPES: Record<FileEncoding, string> = {
  JSON: "application/json",
  ZIP: "application/zip",
  CSV: "text/csv",
  TDMS: "application/x-tdms",
};

const contentType = (encoding: FileOptions["encoding"]): string =>
  typeof encoding === "string"
    ? ENCODING_CONTENT_TYPES[encoding]
    : encoding.contentType;

const UNREACHABLE_CODES = new Set([
  "ECONNREFUSED",
  "ECONNRESET",
  "ETIMEDOUT",
  "EPIPE",
  "UND_ERR_CONNECT_TIMEOUT",
  "UND_ERR_PRX_CONN",
  "UND_ERR_SOCKET",
]);

const DENO_TCP_CONNECT_ERROR = "client error (Connect): tcp connect error";

// Undici's ProxyAgent fails with this when the proxy cannot reach the target.
const PROXY_TUNNEL_FAILURE = /^Proxy response \(50[234]\) !== 200 when HTTP Tunneling$/;

// These codes come before the connection opens, so the request was never sent. Undici
// gives UND_ERR_PRX_CONN when a proxy closes the connection before it opens the tunnel.
const UNSENT_CODES = new Set([
  "ECONNREFUSED",
  "UND_ERR_CONNECT_TIMEOUT",
  "UND_ERR_PRX_CONN",
]);

type CodedError = Error & { code?: unknown; errno?: unknown };

const errorCode = (err: CodedError): unknown => {
  const causeCode =
    typeof err.cause === "object" && err.cause !== null && "code" in err.cause
      ? err.cause.code
      : undefined;
  return causeCode ?? err.code ?? err.errno;
};

// Deno's fetch error has no code, so its cause message is the only signal. The text
// stops at "tcp connect error" so that TLS and DNS failures do not match.
const isDenoConnectFailure = (err: Error): boolean =>
  err.name === "TypeError" &&
  err.cause instanceof Error &&
  err.cause.message.includes(DENO_TCP_CONNECT_ERROR);

const shouldCastToUnreachable = (err: CodedError): boolean => {
  const code = errorCode(err);
  if (typeof code === "string" && UNREACHABLE_CODES.has(code)) return true;
  if (isDenoConnectFailure(err)) return true;
  if (isProxyTunnelFailure(err.cause)) return true;
  return isBrowserFetchFailure(err);
};

// A failure proves the target did not receive the request only when the connection
// to it never opened. A browser hides the cause, so its failures prove nothing.
const isUnsent = (err: CodedError): boolean => {
  const code = errorCode(err);
  if (typeof code === "string" && UNSENT_CODES.has(code)) return true;
  return isDenoConnectFailure(err) || isProxyTunnelFailure(err.cause);
};

const isProxyTunnelFailure = (err: unknown): boolean =>
  err instanceof Error &&
  (PROXY_TUNNEL_FAILURE.test(err.message) || isProxyTunnelFailure(err.cause));

// Browsers hide the cause of a failed fetch, so a certificate failure looks like this.
// The last text is from React Native.
const BROWSER_FETCH_FAILURE =
  /load failed|failed to fetch|networkerror|network error|network request failed/i;

// The fetch of Expo adds this prefix to the error text of the phone.
const EXPO_FETCH_FAILURE = /^fetch failed: /;

const isBrowserFetchFailure = (err: Error): boolean =>
  (err.name === "TypeError" && BROWSER_FETCH_FAILURE.test(err.message)) ||
  EXPO_FETCH_FAILURE.test(err.message);

// A server that closes an HTTP/2 connection with GOAWAY does not process the streams
// after its last stream ID. Undici sends such a request again only if it can replay
// the body. It cannot replay a fetch body, so it fails the request with this error.
const GOAWAY_REFUSAL = /^HTTP\/2: "GOAWAY" frame received with code 0$/;

const isGoAwayRefusal = (err: unknown): boolean =>
  err instanceof Error &&
  err.cause instanceof Error &&
  "code" in err.cause &&
  err.cause.code === "UND_ERR_INFO" &&
  GOAWAY_REFUSAL.test(err.cause.message);

const BROWSER_CERTIFICATE_HINT =
  "The server may be down, may not use TLS, or the browser may not trust its " +
  "certificate.";

const BROWSER_PLAIN_HINT = "The server may be down, or it may use TLS.";

const MIXED_CONTENT_HINT =
  "The page uses HTTPS, so the browser may block a connection without TLS. Connect " +
  "with TLS, or load the page over HTTP.";

// Browsers let a page over HTTPS reach a loopback host without TLS.
const LOOPBACK = /^(localhost|127(\.\d{1,3}){3}|\[?::1\]?)$|\.localhost$/i;

const blocksMixedContent = (target: url.URL): boolean =>
  target.protocol === "http" &&
  typeof location !== "undefined" &&
  location.protocol === "https:" &&
  !LOOPBACK.test(target.host);

// A body read failure comes after the TLS handshake.
const browserHint = (target: url.URL, err: Error, delivered: boolean) => {
  if (delivered || !isBrowserFetchFailure(err)) return undefined;
  if (target.protocol === "https") return BROWSER_CERTIFICATE_HINT;
  if (blocksMixedContent(target)) return MIXED_CONTENT_HINT;
  return BROWSER_PLAIN_HINT;
};

const PROBE_TIMEOUT = TimeSpan.seconds(2);

const isRedirect = ({ type, status }: FetchResponse): boolean =>
  type === "opaqueredirect" || (status >= 300 && status < 400);

const HTTP_STATUS_BAD_REQUEST = 400;
const HTTP_STATUS_CONTENT_TOO_LARGE = 413;

/**
 * The largest request body in bytes that an {@link HTTPClient} sends to a target with
 * no limit of its own. It is the default `RequestSizeLimit` of Freighter's Go router
 * (freighter/go/http/router.go:95), which the spec "should read a body of at most 4 MiB
 * by default" in freighter/go/http/router_test.go pins. The router answers a larger
 * body with HTTP 413. A stream body goes out, since its size is unknown until it is
 * sent.
 */
export const REQUEST_SIZE_LIMIT = 4 * 1024 * 1024;

/**
 * The largest response body in bytes that an {@link HTTPClient} reads into memory by
 * default. It is about the longest string of V8, so Node.js and Chromium could not
 * decode a larger ASCII body as JSON. A download has no limit, since it streams.
 */
export const RESPONSE_SIZE_LIMIT = 512 * 1024 * 1024;

// sizeOf returns the size in bytes of body, or null for a stream.
const sizeOf = (body: FetchInit["body"]): number | null => {
  if (body == null) return 0;
  if (body instanceof Blob) return body.size;
  if (isStream(body)) return null;
  return body.byteLength;
};

const refuseOversize = (size: number | null, url: url.URL, limit: number): void => {
  if (size == null || size <= limit) return;
  throw new RequestTooLarge(
    `[freighter] the request to ${url.toString()} has ${size} bytes, and the ` +
      `client sends at most ${limit}`,
    { size, limit },
  );
};

// estimateSize adds up about the characters of value as JSON, without encoding it. It
// stops soon after the sum passes max.
const estimateSize = (value: unknown, max: number): number => {
  if (typeof value === "string") return value.length + 2;
  if (typeof value !== "object" || value === null) return 4;
  if (ArrayBuffer.isView(value)) return value.byteLength;
  let size = 2;
  if (Array.isArray(value))
    for (const item of value) {
      size += estimateSize(item, max) + 1;
      if (size > max) break;
    }
  else
    for (const [key, item] of Object.entries(value)) {
      if (item === undefined) continue;
      size += key.length + estimateSize(item, max) + 4;
      if (size > max) break;
    }
  return size;
};

const DEFAULT_TIMEOUT = TimeSpan.seconds(60);

// Browser and Node.js timers fire at once past a signed 32-bit count of milliseconds.
const MAX_TIMEOUT = TimeSpan.milliseconds(2 ** 31 - 1);

/** Returns the timeout as a limit, or null when it sets no limit. */
export const limitOf = (timeout: CrudeTimeSpan): TimeSpan | null => {
  if (typeof timeout === "number" && !Number.isFinite(timeout)) return null;
  const span = new TimeSpan(timeout);
  return span.greaterThan(TimeSpan.ZERO) && span.lessThanOrEqual(MAX_TIMEOUT)
    ? span
    : null;
};

/**
 * The single query parameter file transfer params travel on. The server exposes its
 * value to the handler as the "params" request param.
 */
const PARAMS_QUERY_KEY = `${FREIGHTER_METADATA_PREFIX}params`;

/**
 * Appends options.params to target as a single percent-encoded query parameter,
 * validated against options.paramsSchema and JSON-encoded with snake_case keys. Params
 * are always JSON regardless of the transport's body codec — a query string cannot
 * carry a binary encoding. Returns target unchanged when params are absent.
 */
const appendQueryParams = (
  target: string,
  { params, paramsSchema }: FileOptions,
): string => {
  if (params == null) return target;
  const json = binary.JSON_CODEC.encodeString(params, paramsSchema);
  return `${target}${url.buildQueryString({ [PARAMS_QUERY_KEY]: json })}`;
};

/* * Reports whether this engine implements streaming request bodies. */
const detectRequestStreams = (): boolean => {
  let duplexRead = false as boolean;
  try {
    const request = new Request("http://request.streams.probe", {
      method: "POST",
      body: new ReadableStream(),
      get duplex() {
        duplexRead = true;
        return "half";
      },
    } as RequestInit);
    return duplexRead && !request.headers.has(CONTENT_TYPE_HEADER_KEY);
  } catch {
    return false;
  }
};

// Browsers implement streaming request bodies but send them only over HTTP/2 or HTTP/3,
// and the negotiated protocol is unknowable before the request goes out. Everywhere
// else a stream rides HTTP/1.1 chunked, which is what the Core speaks.
const STREAMS_REQUEST_BODIES = runtime.usesNodeNetwork() && detectRequestStreams();

// React Native can have no ReadableStream.
const isStream = (body: unknown): body is ReadableStream<Uint8Array> =>
  typeof ReadableStream !== "undefined" && body instanceof ReadableStream;

// The Response of React Native has no body stream.
const responseStreams = (): boolean =>
  "body" in (Response.prototype as Partial<Response>);

const readAll = async (
  stream: ReadableStream<Uint8Array>,
  // Returns the error for a size that is too large.
  check?: (size: number) => Error | null,
): Promise<Uint8Array<ArrayBuffer>> => {
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    const tooLarge = check?.(size);
    if (tooLarge != null) {
      // Stops the rest of the body. A failure here would hide the size error.
      void reader.cancel(tooLarge).catch(() => {});
      throw tooLarge;
    }
    chunks.push(value);
  }
  const out = new Uint8Array(size);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
};

const toSendableBody = async (body: UploadBody): Promise<UploadBody> => {
  if (STREAMS_REQUEST_BODIES || !isStream(body)) return body;
  // A Response that cannot hold a stream sends its name as text instead.
  if (!responseStreams()) return await readAll(body);
  return await new Response(body).blob();
};

const NO_RESPONSE_STREAM =
  "[freighter] the fetch of this runtime cannot stream a response, so it cannot " +
  "download. In an Expo app, do not set EXPO_PUBLIC_USE_RN_FETCH, so the app keeps " +
  "the fetch of Expo";

/** Configures an {@link HTTPClient}. */
export interface HTTPClientConfig {
  /** The base URL of the API. */
  endpoint: url.URL;
  /** Encodes requests and decodes responses. */
  codec: binary.Codec;
  /** Whether to send requests over HTTPS. Defaults to false. */
  secure?: boolean;
  /**
   * The longest a send waits for its response, body included. Defaults to 60 seconds.
   * A timeout of zero, infinity, or more than 2^31 - 1 milliseconds (about 24.8 days)
   * sets no limit. File transfers have no limit, since their bodies can take longer.
   */
  timeout?: CrudeTimeSpan;
  /** Sends the requests. Defaults to {@link defaultConnector}. */
  connector?: Connector;
  /**
   * Returns the largest request body in bytes that send, upload and checkSize allow for
   * a target. Defaults to {@link REQUEST_SIZE_LIMIT} for each one.
   */
  sizeLimit?: (target: string) => number;
  /**
   * Resolves once sizeLimit knows its limits. The client waits for it before it refuses
   * a body over the limit, and a rejection fails the request. Defaults to no wait.
   */
  sizeLimitReady?: () => Promise<void>;
  /**
   * The largest response body in bytes that the client reads into memory, after
   * decompression. A larger one fails the request. Defaults to
   * {@link RESPONSE_SIZE_LIMIT}. A download has no limit, and neither does a response
   * in a runtime that cannot stream it, such as React Native without Expo.
   */
  responseSizeLimit?: number;
}

/** HTTPClient provides a POST implementation of the Unary protocol. */
export class HTTPClient
  extends MiddlewareCollector
  implements UnaryClient, FileTransport
{
  endpoint: url.URL;
  encoder: binary.Codec;
  private readonly timeout: TimeSpan | null;
  private readonly connector: Connector;
  private readonly sizeLimit: (target: string) => number;
  private readonly sizeLimitReady?: () => Promise<void>;
  private readonly responseSizeLimit: number;

  constructor({
    endpoint,
    codec,
    secure = false,
    timeout = DEFAULT_TIMEOUT,
    connector = defaultConnector(),
    sizeLimit = () => REQUEST_SIZE_LIMIT,
    sizeLimitReady,
    responseSizeLimit = RESPONSE_SIZE_LIMIT,
  }: HTTPClientConfig) {
    super();
    registerErrors();
    this.endpoint = endpoint.replace({ protocol: secure ? "https" : "http" });
    this.encoder = codec;
    this.timeout = limitOf(timeout);
    this.connector = connector;
    this.sizeLimit = sizeLimit;
    this.sizeLimitReady = sizeLimitReady;
    this.responseSizeLimit = responseSizeLimit;

    return new Proxy(this, {
      get: (target, prop, receiver) => {
        if (prop === "endpoint") return this.endpoint;
        return Reflect.get(target, prop, receiver);
      },
    });
  }

  private get defaultHeaders(): Record<string, string> {
    return {
      [CONTENT_TYPE_HEADER_KEY]: this.encoder.contentType,
      [ACCEPT_HEADER_KEY]: this.encoder.contentType,
    };
  }

  /**
   * Sends a request to the target and waits for its response.
   * @throws {Timeout} if no response arrives within the timeout.
   * @throws {Unreachable} if the target cannot be reached.
   * @throws {UntrustedCertificate} if the runtime does not trust the certificate of
   * the target.
   * @throws {NoTLS} if the request uses TLS and the target does not.
   * @throws {RequiresTLS} if the request does not use TLS and the target does. Its
   * cause is an UntrustedCertificate when the runtime does not trust the certificate.
   * @throws {KeyExchangeRefused} in Node with OpenSSL before 3.5, if a Core in cnsa2
   * mode refuses the handshake.
   * @throws {RequestTooLarge} if the body is larger than the limit of the target,
   * before it sends the request, or if the target answers HTTP 413.
   * @throws {ReceiveOverflow} if the response is larger than the client reads.
   */
  async send<RQ extends z.ZodType, RS extends z.ZodType = RQ>(
    target: string,
    req: z.input<RQ> | z.infer<RQ>,
    reqSchema: RQ,
    resSchema: RS,
    params: Record<string, string> = {},
    onResponseError?: (error: Error) => void,
  ): Promise<z.infer<RS>> {
    let res = null as z.infer<RS> | null;
    const url = this.endpoint.child(target);
    await this.executeMiddleware(
      { ...this.context(url), params: { ...params } },
      async (ctx: Context): Promise<Context> => {
        const outCtx: Context = { ...ctx, params: {} };
        // A connector with no setup adds no tick, so requests keep their order.
        if (this.connector.ready != null) await this.connector.ready();
        const { timeout } = this;
        const signal =
          timeout == null ? undefined : AbortSignal.timeout(timeout.milliseconds);
        let httpRes: FetchResponse;
        let data: ArrayBuffer;
        try {
          httpRes = await this.fetch(
            url,
            ctx.target,
            {
              method: "POST",
              body: this.encoder.encode(req, reqSchema),
              headers: { ...this.defaultHeaders, ...ctx.params },
              signal,
            },
            target,
          );
          data = await httpRes.arrayBuffer();
        } catch (e) {
          if (timeout == null || signal?.aborted !== true) throw errors.fromUnknown(e);
          throw new Timeout(
            `[freighter] no response from ${ctx.target} within ${timeout.toString()}`,
            { cause: e },
          );
        }
        if (httpRes.ok) {
          res = this.encoder.decode<RS>(data, resSchema, {
            label: `${target} response`,
          });
          return outCtx;
        }
        throw this.decodeError(data, httpRes, ctx.target, onResponseError);
      },
    );
    if (res == null) throw new Error("Response must be defined");
    return res;
  }

  checkSize<RQ extends z.ZodType>(
    target: string,
    req: z.input<RQ> | z.infer<RQ>,
    reqSchema: RQ,
  ): void {
    const limit = this.sizeLimit(target);
    // A character can take three bytes, and estimateSize counts one.
    const max = limit / 4;
    if (estimateSize(req, max) <= max) return;
    const { byteLength } = this.encoder.encode(req, reqSchema);
    refuseOversize(byteLength, this.endpoint.child(target), limit);
  }

  async upload<RS extends z.ZodType, P extends z.ZodType = z.ZodType>(
    target: string,
    body: UploadBody,
    options: FileOptions<P>,
    resSchema: RS,
  ): Promise<z.infer<RS>> {
    let res = null as z.infer<RS> | null;
    const url = this.endpoint.child(target);
    await this.executeMiddleware(
      this.context(url),
      async (ctx: Context): Promise<Context> => {
        const outCtx: Context = { ...ctx, params: {} };
        // duplex is required by the Fetch standard whenever the body is a stream.
        const init: FetchInit = {
          method: "POST",
          body: await toSendableBody(body),
          headers: {
            ...this.defaultHeaders,
            [CONTENT_TYPE_HEADER_KEY]: contentType(options.encoding),
            ...ctx.params,
          },
          duplex: "half",
        };
        const httpRes = await this.fetch(
          url,
          appendQueryParams(ctx.target, options),
          init,
          target,
        );
        const data = await httpRes.arrayBuffer();
        if (httpRes.ok) {
          res = this.encoder.decode<RS>(data, resSchema, {
            label: `${target} response`,
          });
          return outCtx;
        }
        throw this.decodeError(data, httpRes, ctx.target);
      },
    );
    if (res == null) throw new Error("Response must be defined");
    return res;
  }

  async download<RQ extends z.ZodType, P extends z.ZodType = z.ZodType>(
    target: string,
    req: z.input<RQ> | z.infer<RQ>,
    reqSchema: RQ,
    options: FileOptions<P>,
  ): Promise<ReadableStream<Uint8Array>> {
    let stream = null as ReadableStream<Uint8Array> | null;
    const url = this.endpoint.child(target);
    await this.executeMiddleware(
      this.context(url),
      async (ctx: Context): Promise<Context> => {
        const outCtx: Context = { ...ctx, params: {} };
        const httpRes = await this.fetch(
          url,
          appendQueryParams(ctx.target, options),
          {
            method: "POST",
            body: this.encoder.encode(req, reqSchema),
            headers: {
              ...this.defaultHeaders,
              [ACCEPT_HEADER_KEY]: contentType(options.encoding),
              ...ctx.params,
            },
          },
          target,
        );
        if (httpRes.ok) {
          if (httpRes.body == null)
            throw new Error(
              responseStreams()
                ? "[freighter] response body is empty"
                : NO_RESPONSE_STREAM,
            );
          stream = httpRes.body;
          return outCtx;
        }
        throw this.decodeError(await httpRes.arrayBuffer(), httpRes, ctx.target);
      },
    );
    if (stream == null) throw new Error("Response stream must be defined");
    return stream;
  }

  private context(url: url.URL): Context {
    return {
      target: url.toString(),
      protocol: this.endpoint.protocol,
      params: {},
      role: "client",
    };
  }

  private async fetch(
    url: url.URL,
    target: string,
    request: FetchInit,
    route: string,
  ): Promise<FetchResponse> {
    const cast = async (e: unknown, answered: boolean): Promise<Error> => {
      const err = errors.fromUnknown(e);
      if (request.signal?.aborted === true) return err;
      const tls = asTLSFailure(
        err,
        url,
        this.connector.proxied === true,
        this.connector.missingGroups,
      );
      if (tls != null) return tls;
      if (!shouldCastToUnreachable(err)) return err;
      if (!answered && isBrowserFetchFailure(err)) {
        const mismatch = await this.tlsMismatch(url, err);
        if (mismatch != null) return mismatch;
      }
      const hint = browserHint(url, err, answered);
      const delivered = answered || !isUnsent(err);
      return new Unreachable({ url, cause: err, delivered, hint });
    };
    const send = async (replayable: boolean): Promise<FetchResponse> => {
      try {
        return await this.connector.fetch(target, request);
      } catch (e) {
        if (replayable && isGoAwayRefusal(e)) return await send(false);
        throw await cast(e, false);
      }
    };
    const size = sizeOf(request.body);
    if (size != null && size > this.sizeLimit(route)) await this.sizeLimitReady?.();
    refuseOversize(size, url, this.sizeLimit(route));
    const res = await send(!isStream(request.body));
    const { responseSizeLimit } = this;
    const checkResponse = (size: number): Error | null =>
      size <= responseSizeLimit
        ? null
        : new ReceiveOverflow(
            `[freighter] the response from ${url.toString()} has more than ` +
              `${responseSizeLimit} bytes, the most that the client reads`,
          );
    // The connection can fail after the headers arrive, while the body is read.
    return {
      ok: res.ok,
      status: res.status,
      statusText: res.statusText,
      body: res.body,
      arrayBuffer: async () => {
        try {
          if (res.body == null) return await res.arrayBuffer();
          return (await readAll(res.body, checkResponse)).buffer;
        } catch (e) {
          if (e instanceof ReceiveOverflow) throw e;
          throw await cast(e, true);
        }
      },
    };
  }

  // A browser hides why a request failed, so two more requests find the TLS setting
  // of the target. A CORS preflight cannot follow a redirect, so the failed request
  // cannot show the redirect from a Core with TLS. A GET without TLS that does not
  // follow redirects can: it gets a redirect from a Core with TLS, and a response
  // from a Core without TLS. A no-cors GET with TLS settles only when the browser
  // trusts the certificate.
  private async tlsMismatch(target: url.URL, cause: Error): Promise<Error | null> {
    if (this.connector.proxied === true) return null;
    const name = target.toString();
    const [plain, secure] = await Promise.all([
      this.probe(target, "http", { redirect: "manual" }),
      this.probe(target, "https", { mode: "no-cors" }),
    ]);
    const redirected = typeof plain !== "string" && isRedirect(plain);
    // Only a probe with TLS that fails at once, not one that times out, shows that the
    // browser does not trust the certificate.
    const untrusted = secure === "failed";
    if (target.protocol === "https") {
      if (typeof plain === "string" || !untrusted) return null;
      if (redirected)
        return new UntrustedCertificate(`The certificate of ${name} is not trusted`, {
          cause,
        });
      // A TLS front end can answer plain HTTP with an error, so only a success proves
      // that the target has no TLS.
      return plain.ok ? new NoTLS(`${name} does not use TLS`, { cause }) : null;
    }
    if (typeof secure !== "string")
      return new RequiresTLS(`${name} uses TLS`, { cause });
    if (!redirected) return null;
    if (!untrusted) return new RequiresTLS(`${name} uses TLS`, { cause });
    const certificate = new UntrustedCertificate(
      `The certificate of ${target.replace({ protocol: "https" }).toString()} is not ` +
        "trusted",
      { cause },
    );
    return new RequiresTLS(`${name} uses TLS`, { cause: certificate });
  }

  // Sends a GET to the root of the target with the protocol.
  private async probe(
    target: url.URL,
    protocol: string,
    init: Pick<FetchInit, "mode" | "redirect">,
  ): Promise<FetchResponse | "failed" | "timeout"> {
    const root = new url.URL({ host: target.host, port: target.port, protocol });
    const signal = AbortSignal.timeout(PROBE_TIMEOUT.milliseconds);
    try {
      return await this.connector.fetch(root.toString(), {
        ...init,
        method: "GET",
        headers: {},
        signal,
      });
    } catch (e) {
      // WebKit rejects with an AbortError, not the TimeoutError of the signal.
      const aborted =
        e instanceof Error && (e.name === "TimeoutError" || e.name === "AbortError");
      return signal.aborted || aborted ? "timeout" : "failed";
    }
  }

  private decodeError(
    data: ArrayBuffer,
    httpRes: FetchResponse,
    target: string,
    onResponseError?: (error: Error) => void,
  ): Error {
    const statusError = (): HTTPStatusError =>
      new HTTPStatusError(
        `[freighter] HTTP ${httpRes.status} from ${target}: ${httpRes.statusText}`,
        httpRes.status,
      );
    if (httpRes.status === HTTP_STATUS_CONTENT_TOO_LARGE)
      return new RequestTooLarge(
        `[freighter] ${target} refused the request as too large: HTTP 413`,
      );
    if (httpRes.status !== HTTP_STATUS_BAD_REQUEST) return statusError();
    let decoded: Error | null;
    try {
      decoded = errors.decode(this.encoder.decode(data, errors.payloadZ));
    } catch (e) {
      const err = errors.fromUnknown(e);
      return new HTTPStatusError(
        `[freighter] - failed to decode error: ${httpRes.statusText}: ${err.message}`,
        httpRes.status,
        { cause: e },
      );
    }
    if (decoded != null) onResponseError?.(decoded);
    return decoded ?? statusError();
  }
}
