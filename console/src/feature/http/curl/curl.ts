// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { http } from "@synnaxlabs/client";
import { http as xhttp } from "@synnaxlabs/x";

/** The parts of an endpoint that a cURL command sets. */
export interface Request {
  method: xhttp.Method;
  path: string;
  queryParams: xhttp.QueryParam[];
  headers: xhttp.Header[];
  body: string;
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

/** @returns whether text is a cURL command, as a paste into a path field holds. */
export const is = (text: string): boolean => /^\s*(\$\s+)?curl(\s|$)/.test(text);

const isSecure = ({ transport }: Server): boolean => transport.type === "tls";

const unbracket = (host: string): string => host.replace(/^\[(.*)\]$/, "$1");

const authority = ({ address: { host, port } }: Server): string => {
  const bare = unbracket(host);
  const bracketed = bare.includes(":") ? `[${bare}]` : bare;
  return port == null ? bracketed : `${bracketed}:${port}`;
};

const trimSlashes = (path: string): string => path.replace(/\/+$/, "");

const basePathOf = ({ basePath }: Server): string => {
  const trimmed = trimSlashes(basePath);
  return trimmed === "" || trimmed.startsWith("/") ? trimmed : `/${trimmed}`;
};

/** @returns the URL that each path of an endpoint on the server joins. */
const baseURL = (server: Server): string =>
  `${isSecure(server) ? "https" : "http"}://${authority(server)}${basePathOf(server)}`;

const portOf = (secure: boolean, port: string | number | undefined): number =>
  port == null || port === "" ? (secure ? 443 : 80) : Number(port);

/** @returns the path of url under the base URL of server, or null when outside it. */
const pathUnder = (server: Server, url: URL): string | null => {
  const secure = url.protocol === "https:";
  if (secure !== isSecure(server)) return null;
  if (
    unbracket(url.hostname).toLowerCase() !==
    unbracket(server.address.host).toLowerCase()
  )
    return null;
  if (portOf(secure, url.port) !== portOf(secure, server.address.port)) return null;
  const base = basePathOf(server);
  if (url.pathname === base) return "";
  if (base !== "" && !url.pathname.startsWith(`${base}/`)) return null;
  return url.pathname.slice(base.length);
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
 * Reads a cURL command into the request of an endpoint on a server. Credentials stay
 * out of the request, as the server holds them, and a note says so.
 * @throws {Error} if the command is not a cURL command that the Console can read.
 */
export const parse = (server: Server, command: string): Imported => {
  const req = xhttp.parseCurl(command);
  let url: URL;
  try {
    url = new URL(req.url);
  } catch (cause) {
    throw new Error(`The command sends to ${req.url}, which is not a valid URL`, {
      cause,
    });
  }
  const notes: Note[] = [];
  const params = [...url.searchParams].map(([parameter, value]) => ({
    parameter,
    value,
  }));
  const queryParams = params.filter(({ parameter }) => !isAuthParam(server, parameter));
  const headers = req.headers.filter(({ name }) => !isAuthHeader(server, name));
  if (
    req.user != null ||
    url.username !== "" ||
    headers.length < req.headers.length ||
    queryParams.length < params.length
  )
    notes.push({
      variant: "info",
      message: "Left out credentials of cURL command",
      description: `An endpoint does not store credentials. Set them in the authentication of ${server.name}.`,
    });
  let path = pathUnder(server, url);
  if (path == null) {
    path = url.pathname === "/" ? "" : url.pathname;
    notes.push({
      variant: "warning",
      message: "cURL command sends to another server",
      description: `The command sends to ${url.origin}${url.pathname}, and ${server.name} is at ${baseURL(server)}. The endpoint uses the path of the command. To send to the address of the command, change the server.`,
    });
  }
  return {
    request: { method: req.method, path, queryParams, headers, body: req.body },
    notes,
  };
};

const AUTH_PLACEHOLDERS = {
  token: "<TOKEN>",
  password: "<PASSWORD>",
  key: "<API_KEY>",
} as const;

const joinPath = (base: string, path: string): string => {
  if (path === "") return base;
  return `${trimSlashes(base)}${path.startsWith("/") ? "" : "/"}${path}`;
};

const encodeParam = ({ parameter, value }: xhttp.QueryParam): string =>
  `${encodeURIComponent(parameter)}=${encodeURIComponent(value)}`;

/**
 * @returns a cURL command that sends the request of an endpoint to the server. The
 * command holds no secret of the server: a placeholder such as <TOKEN> stands for it.
 * A body with no Content-Type header gets application/json, as the Driver sends it.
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
    headers.push({ name: "Content-Type", value: "application/json" });
  let url = joinPath(baseURL(server), req.path);
  if (params.length > 0) url += `${url.includes("?") ? "&" : "?"}${params.join("&")}`;
  return xhttp.formatCurl({ method: req.method, url, headers, body: req.body, user });
};
