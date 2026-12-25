// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type binary,
  type CrudeTimeSpan,
  errors,
  sleep,
  sync,
  TimeSpan,
  url,
} from "@synnaxlabs/x";
import * as z from "zod";

import { type Connector, defaultConnector, type Socket } from "@/connector";
import {
  asTLSFailure,
  EOF,
  ReceiveOverflow,
  registerErrors,
  StreamClosed,
  Timeout,
  Unreachable,
} from "@/errors";
import { CONTENT_TYPE_HEADER_KEY, FREIGHTER_METADATA_PREFIX, limitOf } from "@/http";
import { type Context, MiddlewareCollector } from "@/middleware";
import type { Stream, StreamClient } from "@/stream";

const controlMessageZ = z.object({
  type: z.enum(["close", "open"]),
  error: z.optional(errors.payloadZ),
});

type ControlMessage = z.infer<typeof controlMessageZ>;

type Message<P> = { type: "data"; payload: P } | ControlMessage;

const wireMessageZ = z.discriminatedUnion("type", [
  z.object({ type: z.literal("data"), payload: z.unknown() }),
  controlMessageZ,
]);

// The codec applies this schema, so a codec that builds typed payloads itself skips
// parsing them.
const messageZ = <RS extends z.ZodType>(payload: RS) =>
  wireMessageZ.transform((msg, ctx): Message<z.infer<RS>> => {
    if (msg.type !== "data") return msg;
    const res = payload.safeParse(msg.payload);
    if (res.success) return { type: "data", payload: res.data };
    for (const issue of res.error.issues)
      ctx.addIssue({ ...issue, path: ["payload", ...issue.path] });
    return z.NEVER;
  });

export type WebsocketMessage<P = unknown> = {
  type: "data" | "close" | "open";
  error?: errors.Payload;
  payload?: P;
};

/** Limits that keep a WebSocket stream from buffering without bound. */
export interface FlowControl {
  /** Bytes the socket may buffer before send waits for them to go out. */
  sendHighWaterMark: number;
  /**
   * Bytes of unread messages and of message parts not yet joined that a stream may
   * hold before it fails.
   */
  receiveQueueLimit: number;
}

const DEFAULT_FLOW_CONTROL: FlowControl = {
  sendHighWaterMark: 8 * 1024 * 1024,
  receiveQueueLimit: 256 * 1024 * 1024,
};

const DEFAULT_OPEN_TIMEOUT = TimeSpan.seconds(10);

/** Detects a stream that stalls after it opens while its socket stays open. */
export interface KeepAlive {
  /** How often the server sends a keep-alive message. Zero asks for none. */
  interval: CrudeTimeSpan;
  /**
   * How long after the server sent its last keep-alive an open stream fails with
   * Unreachable. The stream fails up to 500 ms after the timeout, so that messages held
   * by a frozen page can arrive first. It applies only when the server sends
   * keep-alives, and must be longer than the interval. The server sends a large message
   * in parts, so a keep-alive waits behind at most one part and the data that the link
   * buffers. The timeout must also cover these on the slowest link. Data messages do
   * not reset the deadline. Defaults to three intervals. A timeout of zero, infinity,
   * or more than 2^31 - 1 milliseconds sets no limit.
   */
  timeout: CrudeTimeSpan;
}

interface ResolvedKeepAlive {
  interval: TimeSpan;
  // Null sets no limit.
  timeout: TimeSpan | null;
}

const DEFAULT_KEEP_ALIVE_INTERVAL = TimeSpan.seconds(5);
const DEFAULT_KEEP_ALIVE_TIMEOUT_FACTOR = 3;

const resolveKeepAlive = ({
  interval: crudeInterval = DEFAULT_KEEP_ALIVE_INTERVAL,
  timeout,
}: Partial<KeepAlive>): ResolvedKeepAlive => {
  const interval = new TimeSpan(crudeInterval);
  if (interval.lessThan(TimeSpan.ZERO))
    throw new Error(`keep-alive interval ${interval.toString()} is negative`);
  const limit = limitOf(timeout ?? interval.mult(DEFAULT_KEEP_ALIVE_TIMEOUT_FACTOR));
  if (!interval.isZero && limit != null && limit.lessThanOrEqual(interval))
    throw new Error(
      `keep-alive timeout ${limit.toString()} must be longer than the interval ${interval.toString()}`,
    );
  return { interval, timeout: limit };
};

const KEEP_ALIVE_PARAM = "keep_alive";
// The server sends keep-alives and part markers as text frames, and every other message
// as a binary frame. Elapsed is the nanoseconds since the stream started, on the
// server's clock. A part marker says that the next binary frame is a part of a message,
// and that more parts follow it. The last part has no marker.
const textMessageZ = z.discriminatedUnion("type", [
  z.object({ type: z.literal("keep_alive"), elapsed: z.number() }),
  z.object({ type: z.literal("part") }),
]);

// The most that the server clock may run slower than the local clock, as a fraction.
const MAX_CLOCK_DRIFT = 1e-3;

const STALL_GRACE = TimeSpan.milliseconds(500);

// WebSocket has no drain event, so send polls bufferedAmount.
const DRAIN_POLL_INTERVAL = TimeSpan.milliseconds(5);

// Data messages stay raw until receive decodes them.
type QueuedMessage = ArrayBuffer | ControlMessage;

type ReceiveCallbacksQueue = Array<{
  resolve: (msg: QueuedMessage) => void;
  reject: (reason: unknown) => void;
}>;

/** WebSocketStream is an implementation of Stream that is backed by a WebSocket. */
class WebSocketStream<
  RQ extends z.ZodType,
  RS extends z.ZodType = RQ,
> implements Stream<RQ, RS> {
  private readonly codec: binary.Codec;
  private readonly reqSchema: RQ;
  private readonly messageZ: ReturnType<typeof messageZ<RS>>;
  private readonly ws: Socket;
  private serverClosed: Error | null;
  private sendClosed: boolean;
  private readonly flowControl: FlowControl;
  private sendTurn: Promise<void> = Promise.resolve();
  private waitingSends = 0;
  private readonly receiveDataQueue: QueuedMessage[] = [];
  private receiveQueueBytes = 0;
  private readonly receiveCallbacksQueue: ReceiveCallbacksQueue = [];
  private readonly resLabel: string;
  private readonly endpoint: url.URL;
  private readonly keepAlive: ResolvedKeepAlive;
  // The local time at which the server sent its latest keep-alive.
  private lastKeepAlive = performance.now();
  private lastKeepAliveReceipt = performance.now();
  // The smallest local receive time minus server send time over all keep-alives.
  private clockOffset = Infinity;
  private stallTimer?: ReturnType<typeof setTimeout>;
  private keepsAlive = false;
  private nextIsPart = false;
  private parts: ArrayBuffer[] = [];
  private partBytes = 0;

  constructor(
    ws: Socket,
    encoder: binary.Codec,
    target: string,
    reqSchema: RQ,
    resSchema: RS,
    flowControl: FlowControl,
    keepAlive: ResolvedKeepAlive,
    endpoint: url.URL,
  ) {
    this.codec = encoder;
    this.endpoint = endpoint;
    this.flowControl = flowControl;
    this.keepAlive = keepAlive;
    this.resLabel = `${target} response`;
    this.reqSchema = reqSchema;
    this.messageZ = messageZ(resSchema);
    this.ws = ws;
    this.sendClosed = false;
    this.serverClosed = null;
    this.listenForMessages();
  }

  async receiveOpenAck(): Promise<void> {
    const msg = await this.receiveMsg();
    if (msg.type === "open") {
      // A server that sends keep-alives sends one before the ack.
      const { timeout } = this.keepAlive;
      if (this.keepsAlive && timeout != null) this.checkStall(timeout);
      return;
    }
    if (msg.type === "data") throw new Error("Unexpected open-ack message type: data");
    if (msg.error == null) throw new Error("Message error must be defined");
    const err = this.serverClosed ?? errors.decode(msg.error);
    throw err ?? new Error(`Unexpected open-ack message type: ${msg.type}`);
  }

  /** Implements the Stream protocol */
  async send(req: z.input<RQ> | z.infer<RQ>): Promise<void> {
    if (this.waitingSends === 0 && !this.sendBufferFull()) return this.write(req);
    // Waiting sends take turns on one chain, so they go out in call order.
    this.waitingSends++;
    const turn = this.sendTurn.then(async () => await this.drain());
    this.sendTurn = turn;
    try {
      await turn;
    } finally {
      this.waitingSends--;
    }
    this.write(req);
  }

  private sendBufferFull(): boolean {
    return (
      this.ws.bufferedAmount > this.flowControl.sendHighWaterMark &&
      this.ws.readyState === WebSocket.OPEN
    );
  }

  private async drain(): Promise<void> {
    while (this.sendBufferFull()) await sleep.sleep(DRAIN_POLL_INTERVAL);
  }

  private write(req: z.input<RQ> | z.infer<RQ>): void {
    if (this.serverClosed != null) throw new EOF();
    if (this.sendClosed) throw new StreamClosed();
    // The socket drops a message sent after it starts to close.
    if (this.ws.readyState !== WebSocket.OPEN) throw new EOF();
    this.ws.send(this.codec.encode({ type: "data", payload: req }));
  }

  /** Implements the Stream protocol */
  async receive(): Promise<z.infer<RS>> {
    if (this.serverClosed != null) throw this.serverClosed;
    const msg = await this.receiveMsg();
    if (msg.type === "data") return msg.payload;
    if (msg.type === "open") throw new Error("Unexpected open message");
    if (msg.error == null) throw new Error("Message error must be defined");
    // A stream that failed on its own already holds the error.
    this.serverClosed ??= errors.decode(msg.error);
    if (this.serverClosed == null) throw new Error("Message error must be defined");
    throw this.serverClosed;
  }

  /** Implements the Stream protocol */
  serverElapsed(): TimeSpan | null {
    if (!this.keepsAlive) return null;
    return TimeSpan.milliseconds(performance.now() - this.clockOffset);
  }

  /** Implements the Stream protocol */
  received(): boolean {
    return this.receiveDataQueue.length !== 0;
  }

  /** Implements the Stream protocol */
  closeSend(): void {
    if (this.sendClosed || this.serverClosed != null) return undefined;
    const msg: WebsocketMessage = { type: "close" };
    try {
      this.ws.send(this.codec.encode(msg));
    } finally {
      this.sendClosed = true;
    }
    return undefined;
  }

  private async receiveMsg(): Promise<Message<z.infer<RS>>> {
    const queued = this.receiveDataQueue.shift();
    if (queued != null && !("type" in queued))
      this.receiveQueueBytes -= queued.byteLength;
    const msg =
      queued ??
      (await new Promise<QueuedMessage>((resolve, reject) =>
        this.receiveCallbacksQueue.push({ resolve, reject }),
      ));
    if ("type" in msg) return msg;
    return this.codec.decode(msg, this.messageZ, { label: this.resLabel });
  }

  private addMessage(msg: QueuedMessage): void {
    const callback = this.receiveCallbacksQueue.shift();
    if (callback != null) return callback.resolve(msg);
    this.receiveDataQueue.push(msg);
    if ("type" in msg) return;
    this.receiveQueueBytes += msg.byteLength;
    if (this.receiveQueueBytes > this.flowControl.receiveQueueLimit) this.overflow();
  }

  // Nothing follows a close, so it answers every waiting receive.
  private addClose(error: errors.Payload): void {
    const msg: ControlMessage = { type: "close", error };
    const waiting = this.receiveCallbacksQueue.splice(0);
    if (waiting.length === 0) return this.addMessage(msg);
    waiting.forEach(({ resolve }) => resolve(msg));
  }

  private overflow(): void {
    const limit = this.flowControl.receiveQueueLimit;
    this.fail(
      new ReceiveOverflow(`stream holds more than ${limit} bytes of unread messages`),
    );
  }

  private checkStall(
    timeout: TimeSpan,
    delay: number = timeout.milliseconds,
    overdue = false,
  ): void {
    this.stallTimer = setTimeout(() => {
      const remaining = timeout.milliseconds - (performance.now() - this.lastKeepAlive);
      if (remaining > 0) return this.checkStall(timeout, remaining);
      // A page that resumes from a freeze can run this timer before the messages that
      // arrived during the freeze, so they get a grace period to run first.
      if (!overdue) return this.checkStall(timeout, STALL_GRACE.milliseconds, true);
      this.fail(
        new Unreachable({
          url: this.endpoint,
          message: `stream received no keep-alive for ${timeout.toString()}`,
        }),
      );
    }, delay);
  }

  private fail(err: Error): void {
    clearTimeout(this.stallTimer);
    this.ws.onmessage = null;
    this.ws.onclose = null;
    this.ws.close();
    this.receiveDataQueue.length = 0;
    this.receiveQueueBytes = 0;
    this.parts = [];
    this.partBytes = 0;
    this.serverClosed = err;
    this.addClose(errors.encode(err));
  }

  private listenForMessages(): void {
    this.ws.onmessage = this.onMessage.bind(this);
    this.ws.onclose = this.onClose.bind(this);
  }

  private onMessage(ev: { data: ArrayBuffer | string }): void {
    if (typeof ev.data !== "string") return this.onBinary(ev.data);
    const msg = parseTextMessage(ev.data);
    if (msg == null) return this.fail(new Error(`unexpected text message: ${ev.data}`));
    if (msg.type === "part") this.nextIsPart = true;
    else this.onKeepAlive(TimeSpan.nanoseconds(msg.elapsed));
  }

  private onBinary(data: ArrayBuffer): void {
    if (!this.nextIsPart && this.parts.length === 0) return this.addMessage(data);
    this.parts.push(data);
    this.partBytes += data.byteLength;
    if (this.nextIsPart) {
      this.nextIsPart = false;
      const { receiveQueueLimit } = this.flowControl;
      if (this.receiveQueueBytes + this.partBytes > receiveQueueLimit) this.overflow();
      return;
    }
    const joined = new Uint8Array(this.partBytes);
    let offset = 0;
    for (const part of this.parts) {
      joined.set(new Uint8Array(part), offset);
      offset += part.byteLength;
    }
    this.parts = [];
    this.partBytes = 0;
    this.addMessage(joined.buffer);
  }

  // A page that resumes from a freeze receives the messages held during the freeze all
  // at once, so the deadline counts from when the server sent its last keep-alive, not
  // from when a message arrived. The smallest offset cancels clock skew. It may rise
  // slowly, so that clock drift does not age fresh keep-alives.
  private onKeepAlive(elapsed: TimeSpan): void {
    const now = performance.now();
    const drift = MAX_CLOCK_DRIFT * (now - this.lastKeepAliveReceipt);
    this.clockOffset = Math.min(now - elapsed.milliseconds, this.clockOffset + drift);
    this.lastKeepAliveReceipt = now;
    const sent = elapsed.milliseconds + this.clockOffset;
    this.lastKeepAlive = Math.max(this.lastKeepAlive, sent);
    this.keepsAlive = true;
  }

  private onClose(ev: { code: number }): void {
    clearTimeout(this.stallTimer);
    this.addClose({
      type: ev.code === CLOSE_NORMAL ? EOF.TYPE : StreamClosed.TYPE,
      data: "",
    });
  }
}

const CLOSE_NORMAL = 1000;

const parseTextMessage = (data: string): z.infer<typeof textMessageZ> | null => {
  try {
    return textMessageZ.parse(JSON.parse(data));
  } catch {
    return null;
  }
};

// The DOM, undici, Deno, and Bun error events carry the error in different fields.
const eventCause = (ev: object): unknown =>
  "error" in ev && ev.error != null ? ev.error : ev;

const eventMessage = (ev: object): string =>
  "message" in ev && typeof ev.message === "string" ? ev.message : "websocket error";

const eventError = (ev: object): Error =>
  new Error(eventMessage(ev), { cause: eventCause(ev) });

// Bun and Deno name a failure from a server that answered: a TLS failure, or an upgrade
// refused with an HTTP status. Node and browsers give no cause for a failed dial, so
// these failures there become Unreachable. A refused upgrade names its status, unlike
// the "non-101 status code" error of every failed dial in Node 22.
const ANSWERED_CODE = /CERT|SIGNATURE|^ERR_TLS_|^ERR_SSL_/;
const ANSWERED_MESSAGE = /TLS handshake|invalid peer certificate|status code: \d/;

const CERTIFICATE_HINT =
  "The server may be down, or the runtime may not trust its certificate";

// Node and browsers hide the cause of a failed dial, so it may be a certificate.
const hidesDialCause = (): boolean => !("Bun" in globalThis) && !("Deno" in globalThis);

const isAnswered = (cause: unknown): boolean => {
  if (typeof cause !== "object" || cause === null) return false;
  if (
    "code" in cause &&
    typeof cause.code === "string" &&
    ANSWERED_CODE.test(cause.code)
  )
    return true;
  return (
    "message" in cause &&
    typeof cause.message === "string" &&
    ANSWERED_MESSAGE.test(cause.message)
  );
};

const AUTHORIZATION_HEADER_KEY = "Authorization";

/** Configures a {@link WebSocketClient}. */
export interface WebSocketClientConfig {
  /** A base URL to use as a prefix for all requests. */
  endpoint: url.URL;
  /** Encodes messages and decodes responses. */
  codec: binary.Codec;
  /** Whether to connect over WSS. Defaults to false. */
  secure?: boolean;
  /** Overrides for the default flow control limits. */
  flowControl?: Partial<FlowControl>;
  /** Opens the WebSockets. Defaults to {@link defaultConnector}. */
  connector?: Connector;
  /**
   * The longest a stream waits to open, from the dial to the server's open ack.
   * Defaults to 10 seconds. A timeout of zero, infinity, or more than 2^31 - 1
   * milliseconds (about 24.8 days) sets no limit.
   */
  openTimeout?: CrudeTimeSpan;
  /** Overrides for the default keep-alive. */
  keepAlive?: Partial<KeepAlive>;
}

/**
 * WebSocketClient is an implementation of StreamClient that is backed by websockets.
 */
export class WebSocketClient extends MiddlewareCollector implements StreamClient {
  baseUrl: url.URL;
  encoder: binary.Codec;
  secure: boolean;
  flowControl: FlowControl;
  private readonly keepAlive: ResolvedKeepAlive;
  private readonly connector: Connector;
  private readonly openTimeout: TimeSpan | null;

  static readonly MESSAGE_TYPE = "arraybuffer";

  /**
   * @throws {Error} if the keep-alive interval is negative, or the keep-alive timeout
   * is not longer than a nonzero interval.
   */
  constructor({
    endpoint,
    codec,
    secure = false,
    flowControl = {},
    connector = defaultConnector(),
    openTimeout = DEFAULT_OPEN_TIMEOUT,
    keepAlive = {},
  }: WebSocketClientConfig) {
    super();
    registerErrors();
    this.secure = secure;
    this.flowControl = { ...DEFAULT_FLOW_CONTROL, ...flowControl };
    this.keepAlive = resolveKeepAlive(keepAlive);
    this.baseUrl = endpoint.replace({ protocol: secure ? "wss" : "ws" });
    this.encoder = codec;
    this.connector = connector;
    this.openTimeout = limitOf(openTimeout);
  }

  withCodec(codec: binary.Codec): WebSocketClient {
    const c = new WebSocketClient({
      endpoint: this.baseUrl,
      codec,
      secure: this.secure,
      flowControl: this.flowControl,
      connector: this.connector,
      openTimeout: this.openTimeout ?? TimeSpan.ZERO,
      keepAlive: {
        interval: this.keepAlive.interval,
        timeout: this.keepAlive.timeout ?? TimeSpan.ZERO,
      },
    });
    c.use(...this.middleware);
    return c;
  }

  /**
   * Implements the StreamClient interface.
   * @throws {UntrustedCertificate} if the runtime names a certificate it does not trust
   * (Bun and Deno).
   * @throws {Unreachable} if the socket fails or closes before it opens, or the server
   * does not ack the open within the open timeout. Another TLS failure or a refused
   * upgrade that the runtime names (Bun and Deno) throws the runtime error instead.
   */
  async stream<RQ extends z.ZodType, RS extends z.ZodType = RQ>(
    target: string,
    reqSchema: RQ,
    resSchema: RS,
  ): Promise<Stream<RQ, RS>> {
    let stream: Stream<RQ, RS> | undefined;
    await this.executeMiddleware(
      { target, protocol: "websocket", params: {}, role: "client" },
      async (ctx: Context): Promise<Context> => {
        const { [AUTHORIZATION_HEADER_KEY]: authorization, ...params } = ctx.params;
        const headers: Record<string, string> =
          authorization == null ? {} : { [AUTHORIZATION_HEADER_KEY]: authorization };
        const ws = await this.connector.dial(this.buildURL(target, params), headers);
        const outCtx: Context = { ...ctx, params: {} };
        ws.binaryType = WebSocketClient.MESSAGE_TYPE;
        stream = await this.wrapSocket(ws, target, reqSchema, resSchema);
        return outCtx;
      },
    );
    return stream as Stream<RQ, RS>;
  }

  private buildURL(target: string, params: Record<string, string>): string {
    const { interval } = this.keepAlive;
    const keepAlive = interval.isZero ? null : interval.nanoseconds.toString();
    const qs = url.buildQueryString(
      {
        [CONTENT_TYPE_HEADER_KEY]: this.encoder.contentType,
        [KEEP_ALIVE_PARAM]: keepAlive,
        ...params,
      },
      FREIGHTER_METADATA_PREFIX,
    );
    return this.baseUrl.child(target).toString() + qs;
  }

  private async wrapSocket<RQ extends z.ZodType, RS extends z.ZodType = RQ>(
    ws: Socket,
    target: string,
    reqSchema: RQ,
    resSchema: RS,
  ): Promise<WebSocketStream<RQ, RS>> {
    const endpoint = this.baseUrl.child(target);
    const opened = new Promise<WebSocketStream<RQ, RS>>((resolve, reject) => {
      const hint =
        endpoint.protocol === "wss" && hidesDialCause() ? CERTIFICATE_HINT : undefined;
      const unreachable = (cause: unknown) =>
        reject(new Unreachable({ url: endpoint, cause, hint }));
      ws.onclose = unreachable;
      ws.onerror = (ev: object) => {
        const cause = eventCause(ev);
        if (isAnswered(cause))
          reject(
            asTLSFailure(cause, endpoint, false, this.connector.missingGroups) ??
              eventError(ev),
          );
        else unreachable(cause);
      };
      // Node fails a blocked port, such as 1, before the dial returns the socket.
      if (ws.readyState === WebSocket.CLOSED) unreachable(undefined);
      ws.onopen = () => {
        ws.onerror = (ev: object) => reject(eventError(ev));
        const oWs = new WebSocketStream<RQ, RS>(
          ws,
          this.encoder,
          target,
          reqSchema,
          resSchema,
          this.flowControl,
          this.keepAlive,
          endpoint,
        );
        oWs
          .receiveOpenAck()
          .then(() => resolve(oWs))
          .catch((err: unknown) => reject(errors.fromUnknown(err)));
      };
    });
    const timeout = this.openTimeout;
    try {
      if (timeout == null) return await opened;
      return await sync.withTimeout(opened, timeout, () => {
        const message = `stream did not open within ${timeout.toString()}`;
        return new Unreachable({ url: endpoint, message, cause: new Timeout(message) });
      });
    } catch (e) {
      ws.close();
      throw errors.fromUnknown(e);
    }
  }
}
