// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  defaultConnector,
  type Middleware,
  trustCA,
  viaTLSProxy,
} from "@synnaxlabs/freighter";
import {
  breaker,
  type CrudeTimeSpan,
  disposable,
  observe,
  record,
  runtime,
  sleep,
  TimeSpan,
  TimeStamp,
  url,
  uuid,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

import { access } from "@/access";
import { arc } from "@/arc";
import { auth } from "@/auth";
import { avatar } from "@/avatar";
import { batch } from "@/batch";
import { calculation } from "@/calculation";
import { can } from "@/can";
import { certificate } from "@/certificate";
import { channel } from "@/channel";
import { color } from "@/color";
import { connection } from "@/connection";
import { control } from "@/control";
import { enumeration } from "@/enumeration";
import { env } from "@/env";
import {
  createErrorsMiddleware,
  isConnectionError,
  UnsupportedRuntimeError,
  ValidationError,
} from "@/errors";
import { ethercat } from "@/ethercat";
import { framer } from "@/framer";
import { git } from "@/git";
import { group } from "@/group";
import { http } from "@/http";
import { icd } from "@/icd";
import { imex } from "@/imex";
import { impact } from "@/impact";
import { installation } from "@/installation";
import { kafka } from "@/kafka";
import { label } from "@/label";
import { labjack } from "@/labjack";
import { license } from "@/license";
import { lineplot } from "@/lineplot";
import { log } from "@/log";
import { logix } from "@/logix";
import { modbus } from "@/modbus";
import { mqtt } from "@/mqtt";
import { ni } from "@/ni";
import { opcua } from "@/opcua";
import { panel } from "@/panel";
import { project } from "@/project";
import { query } from "@/query";
import { rack } from "@/rack";
import { ranger } from "@/ranger";
import { reference } from "@/reference";
import { resource } from "@/resource";
import { retention } from "@/retention";
import { rtsp } from "@/rtsp";
import { scale } from "@/scale";
import { schematic } from "@/schematic";
import { secret } from "@/secret";
import { serial } from "@/serial";
import { sift } from "@/sift";
import { status } from "@/status";
import { table } from "@/table";
import { task } from "@/task";
import { createMismatchFinder } from "@/task/hold";
import { tcp } from "@/tcp";
import { text } from "@/text";
import { Transport } from "@/transport";
import { tree } from "@/tree";
import { udp } from "@/udp";
import { user } from "@/user";
import { video } from "@/video";
import { view } from "@/view";
import { websocket } from "@/websocket";

export const synnaxParamsZ = z.object({
  host: z.string({ error: "Host is required" }).min(1, "Host is required"),
  port: z
    .number({ error: "Port is required" })
    .or(z.string({ error: "Port is required" })),
  username: z.string().min(1, "Username is required").optional(),
  password: zod.sensitive(z.string().min(1, "Password is required")).optional(),
  /** An API key to log in with, in place of a username and password. */
  apiKey: zod.sensitive(z.string().min(1, "API key is required")).optional(),
  /**
   * Stores a new token of apiKey. With it, the client renews the key before it expires,
   * for as long as the client is open. The client uses the token only after the save
   * succeeds, and tries a failed save again.
   */
  // custom, not z.function: parse would wrap the save and check every call
  saveAPIKey: z.custom<auth.SaveAPIKey>((v) => typeof v === "function").optional(),
  /**
   * The part of the API key's lifetime that is left when the client renews it, or warns
   * that it expires. Greater than 0 and less than 1. Defaults to 0.2.
   */
  apiKeyRenewLead: z.number().gt(0).lt(1).optional(),
  /**
   * An OpenID Connect authorization code to log in with once, in place of a username
   * and password.
   */
  oidc: auth.oidcCredentialsZ.optional(),
  /** The token of an earlier login to resume, in place of a username and password. */
  token: zod.sensitive(z.string().min(1)).optional(),
  /**
   * Whether the Core keeps the session token in a cookie the page never sees. For a
   * browser client served by the Core itself.
   */
  sessionCookie: z.boolean().default(false),
  /** Whether the session outlives the client, for a caller that saves its token. */
  sessionPersistent: z.boolean().default(false),
  connectivityPollFrequency: TimeSpan.z.default(TimeSpan.seconds(30)),
  clockSkewThreshold: TimeSpan.z.default(TimeSpan.seconds(1)),
  /** Whether to connect without TLS, to a Core that runs with --insecure. */
  insecure: z.boolean().default(false),
  /** @deprecated Use insecure. Removed in 0.64. */
  // eslint-disable-next-line @typescript-eslint/no-deprecated
  secure: z.boolean().optional(),
  /**
   * The PEM text of a CA certificate that signs the Core's certificate. In Node.js and
   * Bun, the client trusts only this CA. In Deno, it also trusts Deno's default
   * certificates. Insecure true with it is an error, and a page cannot use it.
   */
  caCert: z
    .string()
    .refine((s) => s.includes("-----BEGIN CERTIFICATE-----"), {
      error: "The CA certificate must be PEM text, not a file path",
    })
    .optional(),
  /**
   * The base URL of a TLS proxy that opens the TLS connection to the Core and checks
   * its certificate, such as the CNSA 2.0 proxy of the Console. The client sends each
   * request to <tlsProxy>/<host>/<port>/<path>. It requires TLS, and caCert does not
   * apply. With it, the client reads no TLS setting from the environment or Synnax
   * Desktop.
   */
  tlsProxy: z.url({ protocol: /^https?$/ }).optional(),
  name: z.string().optional(),
  retry: breaker.configZ.optional(),
  /**
   * The longest a stream waits to open, from the dial to the Core's open ack. A
   * hardened streamer retries an open that times out. Defaults to 10 seconds. Zero
   * sets no limit.
   */
  streamOpenTimeout: TimeSpan.z.optional(),
  /**
   * How an open stream detects a stalled connection. The Core sends a keep-alive every
   * interval (5 s, at least 1 s), and a stream that receives no keep-alive sent within
   * the timeout (three intervals) fails with Unreachable. The timeout must be longer
   * than the interval and cover one message part (1 MiB by default), and the data that
   * the link buffers, on the slowest link. A zero interval turns it off.
   */
  streamKeepAlive: z
    .object({ interval: TimeSpan.z, timeout: TimeSpan.z })
    .partial()
    .optional(),
  cache: z.boolean().default(true),
  /**
   * Receives cache errors that have no caller to throw to (listener fan-out, streamer
   * frame handling, background reconciliation). Defaults to console logging.
   */
  // output is unknown, not void: strict void validation would make a
  // caller's `(e) => list.push(e)` throw at error-report time
  onInternalError: z
    .function({ input: z.tuple([z.instanceof(Error)]), output: z.unknown() })
    .optional(),
  /**
   * Receives each failed attempt the client retries: a request that did not reach the
   * Core, a request that the Core lists as safe to send again, or a stream reconnect.
   * Defaults to console.warn.
   */
  onRetry: z
    .function({ input: z.tuple([z.instanceof(Error)]), output: z.unknown() })
    .optional(),
  /**
   * Receives each warning about clock skew between this host and the Core, about a
   * client version that does not match the Core, or about an API key that expires or
   * fails to renew, and the notice that the clock is in sync again. Defaults to
   * console.warn.
   */
  onWarning: z
    .function({ input: z.tuple([z.string()]), output: z.unknown() })
    .optional(),
  /** The clock that the cache's teardown grace reads. Defaults to the system clock. */
  // custom, not z.function: parse would wrap the clock and check every reading
  clock: z.custom<() => TimeStamp>((v) => typeof v === "function").optional(),
  /** Runs on every request and stream the client opens, after its own middleware. */
  // custom, not z.function: parse would wrap each middleware and check every call
  middleware: z
    .custom<Middleware[]>(
      (v) => Array.isArray(v) && v.every((m) => typeof m === "function"),
    )
    .optional(),
});

// a refinement would stop callers from picking fields off synnaxParamsZ
const constructorParamsZ = synnaxParamsZ
  .refine(
    (p) =>
      [
        p.username != null || p.password != null,
        p.apiKey != null,
        p.oidc != null,
      ].filter(Boolean).length <= 1,
    {
      error:
        "Give one of a username and password, an API key, or an OpenID Connect code",
      path: ["apiKey"],
    },
  )
  .refine((p) => p.caCert == null || !p.insecure, {
    error: "caCert requires TLS; leave insecure out or set it to false",
    path: ["insecure"],
  })
  .refine((p) => p.tlsProxy == null || p.caCert == null, {
    error: "The TLS proxy checks the certificate; leave caCert out with tlsProxy",
    path: ["caCert"],
  });

export interface SynnaxParams extends z.input<typeof synnaxParamsZ> {}
export interface ParsedSynnaxParams extends z.infer<typeof synnaxParamsZ> {}

interface ClientParams extends Omit<
  ParsedSynnaxParams,
  "password" | "apiKey" | "saveAPIKey" | "token" | "oidc" | "secure"
> {
  /** @deprecated Use insecure, its inverse. Removed in 0.64. */
  readonly secure: boolean;
}

/**
 * The parameters of the client constructor. The SYNNAX_CLIENT_HOST, SYNNAX_CLIENT_PORT,
 * SYNNAX_CLIENT_API_KEY, SYNNAX_CLIENT_INSECURE, and SYNNAX_CLIENT_CA_CERT environment
 * variables fill the fields left out, and so do their deprecated names without
 * SYNNAX_CLIENT_ (with SYNNAX_SECURE for SYNNAX_CLIENT_INSECURE) when the new name is
 * unset. With no host from either, Synnax Desktop on this computer fills them. A page,
 * such as a browser or an Electron renderer, reads neither.
 */
export interface ConstructorParams extends Omit<SynnaxParams, "host" | "port"> {
  host?: string;
  port?: number | string;
}

const SUPPORT_DOCS =
  "https://docs.synnaxlabs.com/reference/client#typescript-client-support";

// Cloudflare's nodejs_compat sets process.versions.node, so the check comes before the
// client picks a connector.
const edgeRuntime = (): string | undefined => {
  if ("EdgeRuntime" in globalThis) return "The Vercel Edge runtime";
  if (typeof navigator !== "undefined" && navigator.userAgent === "Cloudflare-Workers")
    return "Cloudflare Workers";
  return undefined;
};

const hasSecureRandom = (): boolean => {
  const crypto: unknown = Reflect.get(globalThis, "crypto");
  return typeof crypto === "object" && crypto !== null && "getRandomValues" in crypto;
};

const checkRuntime = (): void => {
  const edge = edgeRuntime();
  if (edge != null)
    throw new UnsupportedRuntimeError(
      `${edge} cannot run the Synnax client. The client keeps a connection open after ` +
        "a request ends, and this runtime stops that work. Run the client in Node.js, " +
        `Bun, Deno, or a browser. See ${SUPPORT_DOCS}`,
    );
  if (!hasSecureRandom())
    throw new UnsupportedRuntimeError(
      "This runtime has no crypto.getRandomValues, which the Synnax client needs to " +
        "make keys. In React Native, install react-native-get-random-values and " +
        "import it before you create the client.",
    );
};

/**
 * The authority a client logs in with: its credentials when both are given, its API
 * key, or its OpenID Connect code, else the token or cookie. A client with none fails
 * its first request with an AuthError.
 */
const authorityOf = ({
  username,
  password,
  apiKey,
  oidc,
  token,
  sessionCookie,
  sessionPersistent,
}: ParsedSynnaxParams): auth.Authority => ({
  credentials:
    username != null && password != null ? { username, password } : undefined,
  apiKey,
  oidc,
  token,
  cookie: sessionCookie,
  persistent: sessionPersistent,
});

const changes = (set: string, del: string): resource.Channels => ({ set, delete: del });

// A null entry is a type with no change channels, whose searches do not stay current.
const RESOURCE_CHANNELS: Record<resource.Type, resource.Channels | null> = {
  arc: changes(arc.SET_CHANNEL_NAME, arc.DELETE_CHANNEL_NAME),
  arc_folder: changes(arc.folder.ACTION_CHANNEL_NAME, arc.folder.DELETE_CHANNEL_NAME),
  builtin: null,
  calculation: changes(calculation.SET_CHANNEL_NAME, calculation.DELETE_CHANNEL_NAME),
  can_bus: changes(can.bus.SET_CHANNEL_NAME, can.bus.DELETE_CHANNEL_NAME),
  certificate: changes(
    certificate.ACTION_CHANNEL_NAME,
    certificate.DELETE_CHANNEL_NAME,
  ),
  channel: changes(channel.ACTION_CHANNEL_NAME, channel.DELETE_CHANNEL_NAME),
  retention_rule: changes(retention.ACTION_CHANNEL_NAME, retention.DELETE_CHANNEL_NAME),
  color: changes(color.ACTION_CHANNEL_NAME, color.DELETE_CHANNEL_NAME),
  commit: null,
  device: null,
  enumeration: changes(
    enumeration.ACTION_CHANNEL_NAME,
    enumeration.DELETE_CHANNEL_NAME,
  ),
  ethercat_master: changes(
    ethercat.master.SET_CHANNEL_NAME,
    ethercat.master.DELETE_CHANNEL_NAME,
  ),
  ethercat_slave: changes(
    ethercat.slave.SET_CHANNEL_NAME,
    ethercat.slave.DELETE_CHANNEL_NAME,
  ),
  framer: null,
  git_remote: changes(git.remote.ACTION_CHANNEL_NAME, git.remote.DELETE_CHANNEL_NAME),
  group: changes(group.ACTION_CHANNEL_NAME, group.DELETE_CHANNEL_NAME),
  http_server: changes(http.server.SET_CHANNEL_NAME, http.server.DELETE_CHANNEL_NAME),
  icd: changes(icd.ACTION_CHANNEL_NAME, icd.DELETE_CHANNEL_NAME),
  kafka_cluster: changes(
    kafka.cluster.SET_CHANNEL_NAME,
    kafka.cluster.DELETE_CHANNEL_NAME,
  ),
  label: changes(label.ACTION_CHANNEL_NAME, label.DELETE_CHANNEL_NAME),
  labjack_device: changes(
    labjack.device.ACTION_CHANNEL_NAME,
    labjack.device.DELETE_CHANNEL_NAME,
  ),
  lineplot: changes(lineplot.SET_CHANNEL_NAME, lineplot.DELETE_CHANNEL_NAME),
  log: changes(log.SET_CHANNEL_NAME, log.DELETE_CHANNEL_NAME),
  logix_controller: changes(
    logix.controller.SET_CHANNEL_NAME,
    logix.controller.DELETE_CHANNEL_NAME,
  ),
  modbus_server: changes(
    modbus.server.SET_CHANNEL_NAME,
    modbus.server.DELETE_CHANNEL_NAME,
  ),
  mqtt_broker: changes(mqtt.broker.SET_CHANNEL_NAME, mqtt.broker.DELETE_CHANNEL_NAME),
  ni_chassis: changes(ni.chassis.SET_CHANNEL_NAME, ni.chassis.DELETE_CHANNEL_NAME),
  ni_device: changes(ni.device.SET_CHANNEL_NAME, ni.device.DELETE_CHANNEL_NAME),
  node: null,
  opcua_server: changes(
    opcua.server.SET_CHANNEL_NAME,
    opcua.server.DELETE_CHANNEL_NAME,
  ),
  panel: changes(panel.SET_CHANNEL_NAME, panel.DELETE_CHANNEL_NAME),
  policy: changes(access.policy.ACTION_CHANNEL_NAME, access.policy.DELETE_CHANNEL_NAME),
  project: changes(project.ACTION_CHANNEL_NAME, project.DELETE_CHANNEL_NAME),
  rack: changes(rack.ACTION_CHANNEL_NAME, rack.DELETE_CHANNEL_NAME),
  range: changes(ranger.ACTION_CHANNEL_NAME, ranger.DELETE_CHANNEL_NAME),
  role: changes(access.role.ACTION_CHANNEL_NAME, access.role.DELETE_CHANNEL_NAME),
  rtsp_camera: changes(rtsp.camera.SET_CHANNEL_NAME, rtsp.camera.DELETE_CHANNEL_NAME),
  scale: changes(scale.ACTION_CHANNEL_NAME, scale.DELETE_CHANNEL_NAME),
  schematic: changes(schematic.SET_CHANNEL_NAME, schematic.DELETE_CHANNEL_NAME),
  schematic_symbol: changes(
    schematic.symbol.ACTION_CHANNEL_NAME,
    schematic.symbol.DELETE_CHANNEL_NAME,
  ),
  secret: changes(secret.ACTION_CHANNEL_NAME, secret.DELETE_CHANNEL_NAME),
  sift_environment: changes(
    sift.environment.SET_CHANNEL_NAME,
    sift.environment.DELETE_CHANNEL_NAME,
  ),
  serial_port: changes(serial.port.SET_CHANNEL_NAME, serial.port.DELETE_CHANNEL_NAME),
  status: changes(status.SET_CHANNEL_NAME, status.DELETE_CHANNEL_NAME),
  table: changes(table.SET_CHANNEL_NAME, table.DELETE_CHANNEL_NAME),
  task: changes(task.ACTION_CHANNEL_NAME, task.DELETE_CHANNEL_NAME),
  tcp_server: changes(tcp.server.SET_CHANNEL_NAME, tcp.server.DELETE_CHANNEL_NAME),
  text_style: changes(text.ACTION_CHANNEL_NAME, text.DELETE_CHANNEL_NAME),
  udp_socket: changes(udp.socket.SET_CHANNEL_NAME, udp.socket.DELETE_CHANNEL_NAME),
  user: changes(user.ACTION_CHANNEL_NAME, user.DELETE_CHANNEL_NAME),
  video: changes(video.SET_CHANNEL_NAME, video.DELETE_CHANNEL_NAME),
  view: changes(view.ACTION_CHANNEL_NAME, view.DELETE_CHANNEL_NAME),
  websocket_server: changes(
    websocket.server.SET_CHANNEL_NAME,
    websocket.server.DELETE_CHANNEL_NAME,
  ),
};

/**
 * Client to perform operations against a Synnax cluster. Reads and writes telemetry
 * through the methods of {@link framer.Client}.
 * @property channels - Creates and retrieves channels.
 * @property connection - The connection state machine.
 */
export default class Synnax extends framer.Client {
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implementAsync(this);
  }

  readonly key: string;
  readonly createdAt: TimeStamp;
  /** The parameters the client connects with. Credentials stay in auth. */
  readonly params: ClientParams;
  readonly ranges: ranger.Client;
  readonly channels: channel.Client;
  readonly calculations: calculation.Client;
  readonly auth: auth.Client;
  readonly users: user.Client;
  readonly avatars: avatar.Client;
  readonly access: access.Client;
  readonly connection: connection.Handle;
  readonly resources: resource.Client;
  readonly impact: impact.Client;
  /** Reads and writes the files of the records of the Core, to keep them in Git. */
  readonly tree: tree.Client;
  readonly projects: project.Client;
  readonly labels: label.Client;
  readonly retentionRules: retention.Client;
  readonly colors: color.Client;
  readonly enumerations: enumeration.Client;
  readonly scales: scale.Client;
  readonly textStyles: text.Client;
  readonly license: license.Client;
  readonly installation: installation.Client;
  readonly statuses: status.Client;
  readonly tasks: task.Client;
  readonly racks: rack.Client;
  readonly ethercat: ethercat.Client;
  readonly http: http.Client;
  readonly kafka: kafka.Client;
  readonly labjack: labjack.Client;
  readonly git: git.Client;
  readonly mqtt: mqtt.Client;
  readonly ni: ni.Client;
  readonly logix: logix.Client;
  readonly modbus: modbus.Client;
  readonly opcua: opcua.Client;
  readonly rtsp: rtsp.Client;
  readonly serial: serial.Client;
  readonly can: can.Client;
  readonly sift: sift.Client;
  readonly tcp: tcp.Client;
  readonly udp: udp.Client;
  readonly websocket: websocket.Client;
  readonly control: control.Client;
  readonly arcs: arc.Client;
  readonly views: view.Client;
  readonly secrets: secret.Client;
  readonly certificates: certificate.Client;
  readonly icds: icd.Client;
  readonly schematics: schematic.Client;
  readonly linePlots: lineplot.Client;
  readonly panels: panel.Client;
  readonly logs: log.Client;
  readonly videos: video.Client;
  readonly tables: table.Client;
  readonly groups: group.Client;
  readonly batch: batch.Client;
  readonly imex: imex.Client;
  /**
   * Carries the items of a document into another one, of any project and Core.
   * @internal
   */
  readonly references: reference.Client;
  private readonly cache: query.Cache;
  private readonly transport: Transport;
  private readonly conn: connection.Client;
  private readonly renewer: auth.APIKeyRenewer;
  // stops the key helper of Synnax Desktop when the client closes
  private readonly closing = new AbortController();

  /** The version of the client. */
  readonly clientVersion: string = __VERSION__;

  /**
   * @param params.host - Hostname of a node in the cluster. Defaults to
   * SYNNAX_CLIENT_HOST, then the Core of Synnax Desktop on this computer.
   * @param params.port - Port of the node in the cluster. Defaults to
   * SYNNAX_CLIENT_PORT, then the port of Synnax Desktop when it gives the host, then
   * 9090.
   * @param params.username - Username for authentication, with params.password.
   * @param params.password - Password for authentication, with params.username.
   * @param params.apiKey - API key for authentication, in place of a username and
   * password. Defaults to SYNNAX_CLIENT_API_KEY, then the key of Synnax Desktop when it
   * gives the host. Used only when no credentials, token, or OpenID Connect code are
   * given.
   * @param params.saveAPIKey - Stores a new token of the API key. With it, the client
   * renews the key before it expires, for as long as the client is open. It needs
   * params.apiKey, and the next start must read the token that it stored. Without it,
   * the client warns before the key expires. Give each client its own key, because a
   * renewal ends the use of the old token in every other client.
   * @param params.apiKeyRenewLead - The part of the key's lifetime that is left when
   * the client renews it, or warns. The default, 0.2, renews a key of 30 days 6 days
   * before its expiry.
   * @param params.oidc - An OpenID Connect authorization code to log in with once.
   * Later logins resume the session it opened.
   * @param params.token - The token of an earlier login to resume instead.
   * @param params.sessionCookie - Whether the Core keeps the token in a cookie the page
   * never sees, for a browser client the Core serves.
   * @param params.sessionPersistent - Whether closing the client leaves its session
   * open, for a caller that saves the session token.
   * @param params.connectivityPollFrequency - Heartbeat cadence while the connection is
   * healthy. Defaults to 30 seconds.
   * @param params.insecure - Whether to connect without TLS. Set it to true for a Core
   * that runs with --insecure. Defaults to false with params.caCert, else to
   * SYNNAX_CLIENT_INSECURE (false with SYNNAX_CLIENT_CA_CERT), then the value of Synnax
   * Desktop when it gives the host, then false.
   * @param params.secure - Deprecated, and removed in 0.64: the opposite of
   * params.insecure. Alone, it logs a warning; it throws if params.insecure disagrees.
   * The deprecated variables log a warning, and apply only when the new name is unset.
   * A Synnax client must be closed when it is no longer needed. This stops the
   * connection machine and closes the change stream.
   * @param params.caCert - The PEM text of a CA certificate that signs the Core's
   * certificate. In Node and Bun, the client trusts only this CA. In Deno, it also
   * trusts Deno's default certificates. When params.insecure and params.caCert are both
   * left out, defaults to the text of the file at SYNNAX_CLIENT_CA_CERT, which Deno
   * reads only with --allow-read. The key helper of Synnax Desktop runs before the
   * first login. If it is gone or fails, that login rejects with an
   * APIKeyUnavailableError, and the connection status gives the reason "auth".
   * @param params.tlsProxy - The base URL of a TLS proxy that opens the TLS connection
   * to the Core and checks its certificate. The client sends each request to
   * <tlsProxy>/<host>/<port>/<path>. With it, insecure defaults to false, and
   * SYNNAX_CLIENT_INSECURE, SYNNAX_CLIENT_CA_CERT, their deprecated names, and Synnax
   * Desktop do not set insecure or the CA.
   * @throws {UnsupportedRuntimeError} In Cloudflare Workers or the Vercel Edge runtime,
   * or if the runtime has no crypto.getRandomValues, as in React Native without a
   * polyfill.
   * @throws {ValidationError} If no host is given, set, or saved by Synnax Desktop, if
   * SYNNAX_CLIENT_PORT, SYNNAX_CLIENT_INSECURE, or a deprecated name it reads is not
   * valid, if insecure and secure disagree, if SYNNAX_CLIENT_CA_CERT is set with
   * SYNNAX_CLIENT_INSECURE true, if the SYNNAX_CLIENT_CA_CERT file is missing, empty,
   * not PEM text, or cannot be read, if the desktop.json of Synnax Desktop cannot be
   * read, if Synnax Desktop is too old, if params.tlsProxy is set with params.insecure
   * true or params.secure false, if params.caCert is set in a page, such as a browser
   * or an Electron renderer, or if params.saveAPIKey is set without params.apiKey.
   * @throws {Error} if params.caCert is set with params.insecure true or with
   * params.tlsProxy, if params.tlsProxy is not an http or https URL, or if
   * params.apiKeyRenewLead is not greater than 0 and less than 1.
   * @throws {Error} in Node, if HTTP_PROXY or HTTPS_PROXY is set to a value that is not
   * an http or https URL.
   */
  constructor(params: ConstructorParams = {}) {
    checkRuntime();
    if (params.saveAPIKey != null && params.apiKey == null)
      throw new ValidationError(
        "saveAPIKey needs apiKey. The client renews only a key that the caller loads, " +
          "not one from Synnax Desktop or SYNNAX_CLIENT_API_KEY.",
      );
    // A page, such as an Electron renderer with nodeIntegration, reads no variables.
    const node = runtime.usesNodeNetwork();
    const { loadAPIKey, ...resolved } = env.resolveParams(
      params,
      node ? globalThis.process?.env : undefined,
      env.nodeSystem(),
    );
    const parsedParams = zod.parse(constructorParamsZ, resolved);
    const {
      host,
      port,
      connectivityPollFrequency,
      clockSkewThreshold,
      insecure,
      retry,
    } = parsedParams;
    const address = new url.URL({ host, port: Number(port) });
    const { caCert } = parsedParams;
    if (caCert != null && !node)
      throw new ValidationError(
        "A page, such as a browser or an Electron renderer, cannot use caCert. Add " +
          "the CA certificate to the operating system certificate store, or connect " +
          "from the Electron main process.",
      );
    const { tlsProxy } = parsedParams;
    let connector = caCert == null ? defaultConnector() : trustCA(caCert);
    if (tlsProxy != null) connector = viaTLSProxy(tlsProxy, connector);
    const transport = new Transport({
      url: address,
      retry,
      insecure,
      onRetry: parsedParams.onRetry,
      // The arrow reads this.conn only when called, after construction completes.
      replayable: (target, error, params) => this.conn.retries(target, error, params),
      sizeLimit: (target) => this.conn.sizeLimit(target),
      connector,
      streamOpenTimeout: parsedParams.streamOpenTimeout,
      streamKeepAlive: parsedParams.streamKeepAlive,
    });
    transport.use(createErrorsMiddleware(address));
    const tokenless = new Transport({ url: address, insecure, connector });
    tokenless.use(createErrorsMiddleware(address));
    // The arrow reads this.channels only when called, after construction completes.
    const retrieveChannels: framer.ChannelRetriever = async (lookups, options) =>
      (
        await this.channels.lookUp(lookups, {
          ...options,
          includePath: lookups.some((l) => typeof l === "string"),
        })
      ).map((ch) => ({
        ...ch.payload,
        path: ch.path,
      }));
    const retrieveTopLevel = async (
      names: channel.Name[],
      project?: project.Lookup,
    ) => {
      // A name of digits has no '.', so it is the path of a channel in no group. The
      // Core fails a request that names a channel that the caller cannot retrieve, but
      // inside an "and" it leaves the channel out.
      const found = await this.channels.retrieve({
        where: { and: [{ path: { in: names } }] },
        project: project == null ? undefined : await this.projects.lookUpKey(project),
      });
      return found.map((ch) => ch.payload);
    };
    super({
      stream: transport.stream,
      unary: transport.unary,
      file: transport.file,
      retrieveChannels,
      retrieveTopLevel,
      lookUpProject: async (lookup) => await this.projects.lookUpKey(lookup),
      onRetry: parsedParams.onRetry,
      // The arrow reads this.conn only when called, after construction completes.
      node: () => this.conn.status.details.nodeKey,
    });
    const cache = new query.Cache({
      openStreamer: parsedParams.cache
        ? async (config) => await this.openStreamer(config)
        : null,
      breaker: retry,
      onStreamLive: () => this.conn.notify({ type: "stream.live" }),
      onStreamDrop: (error) => this.conn.notify({ type: "stream.drop", error }),
      onStreamDenied: (error) => this.conn.notify({ type: "stream.denied", error }),
      onStreamRetry: parsedParams.onRetry,
      onError: parsedParams.onInternalError,
      clock: parsedParams.clock,
    });
    this.cache = cache;
    this.conn = new connection.Client({
      unary: transport.unaryNoRetry,
      tokenless: tokenless.unaryNoRetry,
      address: url.formatAddress(host, Number(port)),
      name: parsedParams.name,
      clockSkewThreshold: new TimeSpan(clockSkewThreshold).abs(),
      requiresStream: parsedParams.cache,
      retry,
      heartbeatInterval: connectivityPollFrequency,
      stream: {
        reset: async () => await cache.reset(),
        ensure: async () => await cache.ensureStreaming(),
      },
      onInternalError: parsedParams.onInternalError,
      onWarning: parsedParams.onWarning,
    });
    this.connection = this.conn;
    cache.onEpoch((epoch) => this.conn.notify({ type: "epoch.advanced", epoch }));
    transport.unary.use(this.conn.middleware());
    const identity = new observe.Observer<user.User | undefined>();
    // The auth client fails fast: login retries belong to the request that triggered
    // them (the breaker-wrapped unary or the check loop), never stacked beneath it.
    const authority = {
      ...authorityOf(parsedParams),
      loadAPIKey:
        loadAPIKey == null
          ? undefined
          : async () => await loadAPIKey(this.closing.signal),
    };
    this.auth = new auth.Client(transport.unaryNoRetry, authority, {
      onUser: (u) => identity.notify(u),
      onSuccess: (session) => {
        this.renewer.start();
        this.conn.notify({ type: "auth.success", session });
      },
      onFailure: (error) => this.conn.notify({ type: "auth.failure", error }),
    });
    this.renewer = new auth.APIKeyRenewer(this.auth, {
      save: parsedParams.saveAPIKey,
      renewLead: parsedParams.apiKeyRenewLead,
      clockSkew: () => this.conn.status.details.clockSkew,
      onWarning: this.conn.onWarning,
    });
    transport.use(this.auth.middleware());
    if (parsedParams.middleware != null) transport.use(...parsedParams.middleware);
    const chCreator = new channel.Writer(transport.unary);
    this.key = uuid.create();
    this.createdAt = TimeStamp.now();
    // Built apart from the field so the deprecated key does not flag the build.
    const clientParams = {
      ...record.omit(
        parsedParams,
        "password",
        "apiKey",
        "saveAPIKey",
        "token",
        "oidc",
        "secure",
      ),
      secure: !parsedParams.insecure,
    };
    this.params = clientParams;
    this.transport = transport;
    const unary = this.transport.unary;
    this.batch = new batch.Client(unary);
    this.resources = new resource.Client({ unary, cache, channels: RESOURCE_CHANNELS });
    this.license = new license.Client({ unary, connection: this.conn, cache });
    this.installation = new installation.Client({
      unary,
      file: this.transport.file,
    });
    this.labels = new label.Client({ unary, cache });
    this.retentionRules = new retention.Client({ unary, cache });
    this.colors = new color.Client({ unary, cache });
    this.enumerations = new enumeration.Client({ unary, cache });
    this.scales = new scale.Client({ unary, cache });
    this.textStyles = new text.Client({ unary, cache });
    this.statuses = new status.Client({ unary, cache });
    this.ranges = new ranger.Client({
      framer: this,
      unary,
      labels: this.labels,
      cache,
    });
    this.groups = new group.Client({
      unary,
      cache,
      batch: this.batch,
      setGroup: {
        channel: (keys, to) => this.channels.setGroupRequest(keys.map(Number), to),
        color: (keys, to) => this.colors.setGroupRequest(keys, to),
        ethercat_master: (keys, to) => this.ethercat.masters.setGroupRequest(keys, to),
        http_server: (keys, to) => this.http.servers.setGroupRequest(keys, to),
        kafka_cluster: (keys, to) => this.kafka.clusters.setGroupRequest(keys, to),
        labjack_device: (keys, to) => this.labjack.devices.setGroupRequest(keys, to),
        lineplot: (keys, to) => this.linePlots.setGroupRequest(keys, to),
        log: (keys, to) => this.logs.setGroupRequest(keys, to),
        logix_controller: (keys, to) =>
          this.logix.controllers.setGroupRequest(keys, to),
        modbus_server: (keys, to) => this.modbus.servers.setGroupRequest(keys, to),
        mqtt_broker: (keys, to) => this.mqtt.brokers.setGroupRequest(keys, to),
        ni_chassis: (keys, to) => this.ni.chassis.setGroupRequest(keys, to),
        ni_device: (keys, to) => this.ni.devices.setGroupRequest(keys, to),
        opcua_server: (keys, to) => this.opcua.servers.setGroupRequest(keys, to),
        rack: (keys, to) => this.racks.setGroupRequest(keys.map(Number), to),
        rtsp_camera: (keys, to) => this.rtsp.cameras.setGroupRequest(keys, to),
        schematic: (keys, to) => this.schematics.setGroupRequest(keys, to),
        schematic_symbol: (keys, to) =>
          this.schematics.symbols.setGroupRequest(keys, to),
        serial_port: (keys, to) => this.serial.ports.setGroupRequest(keys, to),
        sift_environment: (keys, to) =>
          this.sift.environments.setGroupRequest(keys, to),
        table: (keys, to) => this.tables.setGroupRequest(keys, to),
        tcp_server: (keys, to) => this.tcp.servers.setGroupRequest(keys, to),
        udp_socket: (keys, to) => this.udp.sockets.setGroupRequest(keys, to),
        video: (keys, to) => this.videos.setGroupRequest(keys, to),
        websocket_server: (keys, to) =>
          this.websocket.servers.setGroupRequest(keys, to),
      },
    });
    this.projects = new project.Client({
      unary,
      file: this.transport.file,
      cache,
    });
    this.channels = new channel.Client({
      framer: this,
      unary,
      writer: chCreator,
      cache,
      batch: this.batch,
      groups: this.groups,
      projects: this.projects,
      node: () => this.conn.status.details.nodeKey,
    });
    this.calculations = new calculation.Client({
      unary,
      cache,
      statuses: this.statuses,
      channels: this.channels,
    });
    this.control = new control.Client({ unary, cache });
    this.users = new user.Client({
      unary,
      auth: this.auth,
      cache,
      batch: this.batch,
      connection: this.conn,
      identity,
    });
    this.avatars = new avatar.Client({
      unary,
      cache,
      caller: () => this.auth.subject,
    });
    this.access = new access.Client({
      unary,
      cache,
      users: this.users,
      caller: () => this.auth.subject,
    });
    this.tasks = new task.Client({
      unary,
      framer: this,
      cache,
      channels: this.channels.store,
      groups: this.groups.store,
      statuses: this.statuses,
      lookUpChannels: async (lookups, project) =>
        await this.channels.lookUp(lookups, { project }),
      closing: this.closing.signal,
      findMismatch: createMismatchFinder({
        connection: this.conn,
        cache,
        // The arrow reads this.racks only when called, after construction completes.
        racks: () => this.racks.store,
      }),
      onConfigChange: (tasks) => this.channels.refreshTaskUses(tasks),
    });
    this.impact = new impact.Client({
      unary,
      unaryNoRetry: this.transport.unaryNoRetry,
      file: this.transport.file,
      cached: { channels: this.channels, groups: this.groups, tasks: this.tasks },
    });
    this.tree = new tree.Client({ unary, file: this.transport.file });
    this.racks = new rack.Client({
      unary,
      tasks: this.tasks,
      cache,
      statuses: this.statuses,
    });
    const refit: task.RefitConfig = {
      lookUpChannels: async (lookups, project) =>
        await this.channels.lookUp(lookups, { project }),
      refreshTasks: async (device) => {
        await this.tasks.retrieve({ where: { devices: [device] } });
      },
    };
    this.ethercat = new ethercat.Client({ unary, cache, statuses: this.statuses });
    this.http = new http.Client({ unary, cache, statuses: this.statuses });
    this.kafka = new kafka.Client({ unary, cache, statuses: this.statuses });
    this.labjack = new labjack.Client({
      unary,
      cache,
      statuses: this.statuses,
      ...refit,
    });
    this.mqtt = new mqtt.Client({ unary, cache, statuses: this.statuses });
    this.sift = new sift.Client({
      unary,
      cache,
      statuses: this.statuses,
      tasks: this.tasks,
    });
    this.ni = new ni.Client({
      unary,
      cache,
      statuses: this.statuses,
      ...refit,
    });
    this.logix = new logix.Client({ unary, cache, statuses: this.statuses });
    this.modbus = new modbus.Client({ unary, cache, statuses: this.statuses });
    this.opcua = new opcua.Client({
      unary,
      cache,
      statuses: this.statuses,
      tasks: this.tasks,
    });
    this.rtsp = new rtsp.Client({ unary, cache, statuses: this.statuses });
    this.serial = new serial.Client({
      unary,
      cache,
      statuses: this.statuses,
      tasks: this.tasks,
    });
    this.can = new can.Client({
      unary,
      cache,
      statuses: this.statuses,
      tasks: this.tasks,
    });
    this.tcp = new tcp.Client({ unary, cache, statuses: this.statuses });
    this.udp = new udp.Client({ unary, cache, statuses: this.statuses });
    this.websocket = new websocket.Client({ unary, cache, statuses: this.statuses });
    this.arcs = new arc.Client({
      unary,
      stream: this.transport.stream,
      tasks: this.tasks,
      cache,
      statuses: this.statuses,
      batch: this.batch,
    });
    this.views = new view.Client({ unary, cache });
    this.secrets = new secret.Client({
      unary,
      cache,
    });
    this.certificates = new certificate.Client({ unary, cache });
    this.git = new git.Client({
      unary,
      unaryNoRetry: this.transport.unaryNoRetry,
      cache,
    });
    this.icds = new icd.Client({ unary, cache });
    this.schematics = new schematic.Client({
      unary,
      file: this.transport.file,
      cache,
      groupStore: this.groups.store,
    });
    this.linePlots = new lineplot.Client({ unary, cache });
    this.panels = new panel.Client({
      unary,
      cache,
    });
    this.logs = new log.Client({ unary, cache });
    this.videos = new video.Client({ unary, cache });
    this.tables = new table.Client({ unary, cache });
    this.imex = new imex.Client({ file: this.transport.file });
    this.references = new reference.Client({
      named: cache,
      connection: this.conn,
      channels: this.channels,
      enumerations: this.enumerations,
      symbols: this.schematics.symbols,
      pages: {
        schematic: this.schematics,
        lineplot: this.linePlots,
        log: this.logs,
        table: this.tables,
      },
    });
  }

  /**
   * Awaits the connection becoming usable: success, or warning when the cluster refuses
   * live updates. Idempotent: resolves immediately when already connected.
   * @throws {AuthError} on a definitive credential rejection.
   * @throws {Unreachable} when the cluster cannot be reached after the configured retry
   * budget.
   * @throws {NoTLS | RequiresTLS | UntrustedCertificate | KeyExchangeRefused} when the
   * TLS connection to the cluster fails.
   * @throws {DisconnectedError} when the client is closed before an attempt fails. A
   * close after a failed attempt throws the error of that attempt.
   * @throws {Error} if the timeout elapses first.
   */
  async connect({ timeout }: ConnectOptions = {}): Promise<connection.Status> {
    const { status } = this.conn;
    // a key that failed to load may load now, for example once Synnax Desktop opens
    if (
      status.variant === "error" &&
      status.details.reason === "auth" &&
      this.auth.apiKeyLoadable
    )
      this.conn.notify({ type: "credentials.replaced" });
    return await this.conn.connect(timeout);
  }

  /** Supplies new credentials after an auth failure and resumes connecting. */
  reauthenticate(credentials: auth.Credentials): void {
    this.auth.setCredentials(credentials);
    this.conn.notify({ type: "credentials.replaced" });
  }

  /**
   * Resumes the session that the token names after an auth failure, without a new
   * client, and resumes connecting. The client stops using its earlier credentials.
   */
  resume(token: string): void {
    this.auth.setToken(token);
    this.conn.notify({ type: "credentials.replaced" });
  }

  /**
   * Closes the client: stops the connection check loop and the renewal of the API key,
   * tears down the query cache and its change stream, then lets go of the session. A
   * session this client logged in with ends; one resumed from a saved token or cookie
   * stays open. Waits at most 3 seconds for a save of a new API key, and as long for
   * the Core to end the session. When the Core cannot be reached or does not answer in
   * time, the session is left to idle out.
   * @throws {AggregateError} carrying every underlying close failure.
   */
  async close(): Promise<void> {
    this.closing.abort();
    const results = await Promise.allSettled([
      this.conn.close(),
      this.cache.close(),
      // A save can close the client, and then waits for this close.
      Promise.race([this.renewer.stop(), sleep.sleep(LOGOUT_DEADLINE)]),
    ]);
    const failures: unknown[] = results
      .filter((r) => r.status === "rejected")
      .map((r) => r.reason);
    // Nothing sends requests any more, so no check can log in again during the logout.
    try {
      await Promise.race([this.auth.release(), sleep.sleep(LOGOUT_DEADLINE)]);
    } catch (err) {
      if (!isConnectionError(err)) failures.push(err);
    }
    if (failures.length > 0)
      throw new AggregateError(failures, "failed to close the client");
  }
}

const LOGOUT_DEADLINE = TimeSpan.seconds(3);

export interface ConnectOptions {
  /**
   * Maximum time to wait before rejecting. Without it, connect rejects when
   * the connection escalates to error(unreachable) after its retry budget.
   */
  timeout?: CrudeTimeSpan;
}
