// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export {
  type Connector,
  defaultConnector,
  type Dial,
  type Fetch,
  type FetchInit,
  type FetchResponse,
  type Socket,
  subprotocols,
  trustCA,
  viaTLSProxy,
} from "@/connector";
export {
  type CertificateProblem,
  EOF,
  FreighterError,
  HTTPStatusError,
  Interrupted,
  KeyExchangeRefused,
  NoTLS,
  ReceiveOverflow,
  RequestTooLarge,
  RequiresTLS,
  StreamClosed,
  Timeout,
  Unreachable,
  UntrustedCertificate,
  type UntrustedCertificateOptions,
} from "@/errors";
export type { FileEncoding, FileOptions, FileTransport, UploadBody } from "@/file";
export {
  HTTPClient,
  type HTTPClientConfig,
  REQUEST_SIZE_LIMIT,
  RESPONSE_SIZE_LIMIT,
} from "@/http";
export type { Context, Middleware, Next } from "@/middleware";
export type { Stream, StreamClient } from "@/stream";
export { lost, type Replayable, type UnaryClient, unaryWithBreaker } from "@/unary";
export type { WebsocketMessage } from "@/websocket";
export {
  type FlowControl,
  type KeepAlive,
  WebSocketClient,
  type WebSocketClientConfig,
} from "@/websocket";
