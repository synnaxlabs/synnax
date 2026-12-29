// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http } from "@synnaxlabs/client";
import type { http as xhttp } from "@synnaxlabs/x";

import { formatCommand, isProgram, parseCommand } from "@/feature/http/curl/command";

/** The parts of an endpoint that a cURL command sets. */
export interface Request {
  method: xhttp.Method;
  path: string;
  queryParams: xhttp.QueryParam[];
  headers: xhttp.Header[];
  body: string;
  /**
   * contentType is the Content-Type of the body when headers hold none. An endpoint
   * that drops the body drops it too.
   */
  contentType?: string;
}

/** A change that an import made to the command, which the user must know of. */
export interface Note {
  variant: "info" | "warning";
  message: string;
  description: string;
}

export interface Imported {
  request: Request;
  notes: Note[];
}

type Server = Pick<
  http.server.Server,
  "name" | "transport" | "address" | "basePath" | "auth"
>;

/**
 * @returns whether text is a cURL command, as a paste into a path field holds: the
 * curl program, then at least one more word.
 */
export const is = (text: string): boolean => {
  const words = text.trim().split(/\s+/);
  if (words[0] === "$") words.shift();
  const [program, next] = words;
  return program != null && next != null && isProgram(program);
};

const isSecure = ({ transport }: Server): boolean => transport.type === "tls";

const removeBrackets = (host: string): string => host.replace(/^\[(.*)\]$/, "$1");

const authority = ({ address: { host, port } }: Server): string => {
  const bare = removeBrackets(host);
  const bracketed = bare.includes(":") ? `[${bare}]` : bare;
  return port == null ? bracketed : `${bracketed}:${port}`;
};

const trimSlashes = (path: string): string => path.replace(/\/+$/, "");

const PATH_MARKS = "-._~!$&'()*+,;=:@/";

const isHex = (byte: number | undefined): boolean =>
  byte != null && /^[0-9a-fA-F]$/.test(String.fromCharCode(byte));

/**
 * @returns path with each byte that a URL path cannot hold percent-encoded, as the
 * Driver encodes it. An escape that path holds stays as it is.
 */
const encodePath = (path: string): string => {
  const bytes = new TextEncoder().encode(path);
  let encoded = "";
  bytes.forEach((byte, i) => {
    const c = String.fromCharCode(byte);
    const escape = c === "%" && isHex(bytes[i + 1]) && isHex(bytes[i + 2]);
    if (escape || (byte < 128 && /[A-Za-z0-9]/.test(c)) || PATH_MARKS.includes(c))
      encoded += c;
    else encoded += `%${byte.toString(16).toUpperCase().padStart(2, "0")}`;
  });
  return encoded;
};

const basePathOf = ({ basePath }: Server): string => {
  const trimmed = trimSlashes(basePath);
  return trimmed === "" || trimmed.startsWith("/") ? trimmed : `/${trimmed}`;
};

/** @returns the URL that each path of an endpoint on the server joins. */
const baseURL = (server: Server): string =>
  `${isSecure(server) ? "https" : "http"}://${authority(server)}${encodePath(basePathOf(server))}`;

const portOf = (secure: boolean, port: string | number | undefined): number =>
  port == null || port === "" ? (secure ? 443 : 80) : Number(port);

/** @returns the path of url under the base URL of server, or null when outside it. */
const pathUnder = (server: Server, url: URL): string | null => {
  const secure = url.protocol === "https:";
  if (secure !== isSecure(server)) return null;
  if (
    removeBrackets(url.hostname).toLowerCase() !==
    removeBrackets(server.address.host).toLowerCase()
  )
    return null;
  if (portOf(secure, url.port) !== portOf(secure, server.address.port)) return null;
  const base = encodePath(basePathOf(server));
  const path = encodePath(url.pathname);
  if (path === base) return "";
  if (base !== "" && !path.startsWith(`${base}/`)) return null;
  return path.slice(base.length);
};

const isAuthHeader = (server: Server, name: string): boolean => {
  const lower = name.toLowerCase();
  return (
    lower === "authorization" ||
    (server.auth.type === "api_key_header" &&
      lower === server.auth.header.toLowerCase())
  );
};

const isAuthParam = (server: Server, parameter: string): boolean =>
  server.auth.type === "api_key_query_param" && parameter === server.auth.parameter;

/**
 * @returns the last of items of each key, in the order of those last items, and the
 * keys that items repeat.
 */
const lastOfEach = <T>(items: T[], keyOf: (item: T) => string): [T[], string[]] => {
  const last = new Map<string, T>();
  const repeated = new Set<string>();
  for (const item of items) {
    const key = keyOf(item);
    if (last.delete(key)) repeated.add(key);
    last.set(key, item);
  }
  return [[...last.values()], [...repeated]];
};

const codeList = (names: string[]): string => names.map((n) => `\`${n}\``).join(", ");

/**
 * Reads a cURL command into the request of an endpoint on a server. Credentials stay
 * out of the request, as the server holds them, and a note says so.
 * @throws {Error} if the command is not a cURL command that the Console can read.
 */
export const parse = (server: Server, command: string): Imported => {
  const req = parseCommand(command);
  let url: URL;
  try {
    url = new URL(req.url);
  } catch (cause) {
    throw new Error(`The command sends to \`${req.url}\`, which is not a valid URL`, {
      cause,
    });
  }
  const notes: Note[] = [];
  const params = [...url.searchParams].map(([parameter, value]) => ({
    parameter,
    value,
  }));
  const sentParams = params.filter(({ parameter }) => !isAuthParam(server, parameter));
  const sentHeaders = req.headers.filter(({ name }) => !isAuthHeader(server, name));
  if (
    req.user != null ||
    url.username !== "" ||
    sentHeaders.length < req.headers.length ||
    sentParams.length < params.length
  )
    notes.push({
      variant: "info",
      message: "Left out credentials of cURL command",
      description: `An endpoint does not store credentials. Set them in the authentication of ${server.name}.`,
    });
  const empty = sentHeaders.filter(({ value }) => value === "").map(({ name }) => name);
  if (empty.length > 0)
    notes.push({
      variant: "warning",
      message: "Left out empty headers of cURL command",
      description: `An endpoint sends no header without a value. The import left out ${codeList(empty)}.`,
    });
  const [headers, repeatedHeaders] = lastOfEach(
    sentHeaders.filter(({ value }) => value !== ""),
    ({ name }) => name.toLowerCase(),
  );
  const [queryParams, repeatedParams] = lastOfEach(
    sentParams,
    ({ parameter }) => parameter,
  );
  const repeated = [...repeatedParams, ...repeatedHeaders];
  if (repeated.length > 0)
    notes.push({
      variant: "warning",
      message: "Left out repeated values of cURL command",
      description: `An endpoint sends one value for each header and query parameter. The import kept the last value of ${codeList(repeated)}.`,
    });
  if (req.rest != null)
    notes.push({
      variant: "warning",
      message: "Left out end of cURL command",
      description: `The shell runs ${codeList([req.rest])} apart from curl, so the endpoint does not send it.`,
    });
  let path = pathUnder(server, url);
  if (path == null) {
    path = url.pathname === "/" ? "" : encodePath(url.pathname);
    notes.push({
      variant: "warning",
      message: "cURL command sends to another server",
      description: `The command sends to ${url.origin}${url.pathname}, and ${server.name} is at ${baseURL(server)}. The endpoint uses the path of the command. To send to the address of the command, change the server.`,
    });
  }
  const request: Request = {
    method: req.method,
    path,
    queryParams,
    headers,
    body: req.body,
  };
  if (req.contentType != null) request.contentType = req.contentType;
  return { request, notes };
};

const AUTH_PLACEHOLDERS = {
  token: "<TOKEN>",
  password: "<PASSWORD>",
  key: "<API_KEY>",
} as const;

/**
 * @returns the URL of a path under base, as the Driver joins them. A query in path
 * goes before the query parameters, and a fragment in path is not sent.
 */
const joinPath = (base: string, path: string): [string, string] => {
  const end = path.search(/[?#]/);
  const requestPath = end < 0 ? path : path.slice(0, end);
  const query = end >= 0 && path[end] === "?" ? path.slice(end + 1).split("#")[0] : "";
  if (requestPath === "") return [base, query];
  const sep = requestPath.startsWith("/") ? "" : "/";
  return [`${trimSlashes(base)}${sep}${encodePath(requestPath)}`, query];
};

const encodeParam = ({ parameter, value }: xhttp.QueryParam): string =>
  `${encodeURIComponent(parameter)}=${encodeURIComponent(value)}`;

/**
 * @returns a cURL command that sends the request of an endpoint to the server. The
 * command holds no secret of the server: a placeholder such as <TOKEN> stands for it.
 * A body with no Content-Type header or contentType gets application/json, as the
 * Driver sends it.
 */
export const format = (server: Server, req: Request): string => {
  const headers = [...req.headers];
  const params = req.queryParams.map(encodeParam);
  let user: string | undefined;
  const { auth } = server;
  if (auth.type === "bearer")
    headers.push({ name: "Authorization", value: `Bearer ${AUTH_PLACEHOLDERS.token}` });
  else if (auth.type === "basic")
    user = `${auth.username}:${AUTH_PLACEHOLDERS.password}`;
  else if (auth.type === "api_key_header")
    headers.push({ name: auth.header, value: AUTH_PLACEHOLDERS.key });
  else if (auth.type === "api_key_query_param")
    params.push(`${encodeURIComponent(auth.parameter)}=${AUTH_PLACEHOLDERS.key}`);
  if (
    req.body !== "" &&
    !headers.some(({ name }) => name.toLowerCase() === "content-type")
  )
    headers.push({
      name: "Content-Type",
      value: req.contentType ?? "application/json",
    });
  const [path, query] = joinPath(baseURL(server), req.path);
  const queries = [query, ...params].filter((q) => q !== "");
  const url = queries.length === 0 ? path : `${path}?${queries.join("&")}`;
  return formatCommand({ method: req.method, url, headers, body: req.body, user });
};
