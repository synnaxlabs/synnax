// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Connector,
  defaultConnector,
  type FileTransport,
  HTTPClient,
  type HTTPClientConfig,
  type KeepAlive,
  type Middleware,
  type Replayable,
  type UnaryClient,
  unaryWithBreaker,
  WebSocketClient,
} from "@synnaxlabs/freighter";
import { binary, type breaker, type CrudeTimeSpan, type url } from "@synnaxlabs/x";

import { registerErrors } from "@/errors";

/** Configures a {@link Transport}. */
export interface TransportConfig {
  /** The address of the Core. */
  url: url.URL;
  /** How the unary client retries a request that fails. Defaults to the breaker's. */
  retry?: breaker.Config;
  /** Whether to connect without TLS, to a Core that runs with --insecure. */
  insecure: boolean;
  /** Receives each failed attempt that the unary client retries. */
  onRetry?: (error: Error) => void;
  /**
   * Allows the unary client to retry a request that the Core may have received.
   * Defaults to allowing none.
   */
  replayable?: Replayable;
  /**
   * Returns the largest request in bytes that the Core takes on a route. Defaults to
   * Freighter's `REQUEST_SIZE_LIMIT` for each one.
   */
  sizeLimit?: (target: string) => number;
  /**
   * Opens the connections. Defaults to the global fetch and WebSocket. In Node,
   * defaults to a connector that trusts the operating system certificate store and
   * uses the proxy that HTTP_PROXY or HTTPS_PROXY names.
   */
  connector?: Connector;
  /**
   * The longest a request waits for its response, body included. File transfers have no
   * limit. Defaults to 60 seconds. Zero or infinity sets no limit. A function gives the
   * limit of each target, or undefined for the default.
   */
  requestTimeout?: HTTPClientConfig["timeout"];
  /**
   * The longest a stream waits to open. Defaults to 10 seconds. Zero or infinity sets
   * no limit.
   */
  streamOpenTimeout?: CrudeTimeSpan;
  /** How an open stream detects a stalled connection. See {@link KeepAlive}. */
  streamKeepAlive?: Partial<KeepAlive>;
}

export class Transport {
  readonly url: url.URL;
  readonly unary: UnaryClient;
  /**
   * The unary client without the breaker's retry wrapper, for callers that own their
   * retry policy (the connection checker). Shares middleware with {@link unary}.
   */
  readonly unaryNoRetry: UnaryClient;
  readonly file: FileTransport;
  readonly stream: WebSocketClient;

  constructor({
    url,
    retry = {},
    insecure,
    onRetry,
    replayable,
    sizeLimit,
    connector = defaultConnector(),
    requestTimeout,
    streamOpenTimeout,
    streamKeepAlive,
  }: TransportConfig) {
    registerErrors();
    const secure = !insecure;
    this.url = url.child("/api/v1/");
    const codec = new binary.JSONCodec();
    // The streaming file client and the unary client share one HTTPClient, so
    // middleware (e.g. auth) registered through unary applies to file too. The file
    // client deliberately skips the breaker's retry wrapper: an upload body may be a
    // one-shot ReadableStream that cannot be re-sent on a retry.
    const http = new HTTPClient({
      endpoint: this.url,
      codec,
      secure,
      connector,
      sizeLimit,
      timeout: requestTimeout,
    });
    this.unary = unaryWithBreaker(http, retry, onRetry, replayable);
    this.unaryNoRetry = http;
    this.file = http;
    this.stream = new WebSocketClient({
      endpoint: this.url,
      codec,
      secure,
      connector,
      openTimeout: streamOpenTimeout,
      keepAlive: streamKeepAlive,
    });
  }

  use(...middleware: Middleware[]): void {
    this.unary.use(...middleware);
    this.stream.use(...middleware);
  }
}
