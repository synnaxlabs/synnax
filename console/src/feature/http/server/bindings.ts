// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, http, type icd, type Synnax } from "@synnaxlabs/client";
import type { http as xhttp } from "@synnaxlabs/x";

import { ICD } from "@/platform/icd";
import type { Task } from "@/platform/task";

/** A request that a task sends to a server. */
export interface Request {
  method: xhttp.Method;
  path: string;
  query: xhttp.QueryParam[];
}

const NO_REQUEST: Request = { method: "GET", path: "", query: [] };

/**
 * @returns the request that message sends with bindings, as the Core keys it: its
 * method, its path with the value of each path parameter in place of each {name} that
 * names it, and each query parameter that has a value, in order. A parameter takes the
 * string value of its binding, else its default, and a parameter with neither is left
 * out. A message with no HTTP request, or no message, sends a GET request with an
 * empty path.
 */
export const requestOf = (
  message: Pick<icd.Message, "http"> | undefined,
  bindings: icd.WriteBinding[] = [],
): Request => {
  if (message?.http == null) return NO_REQUEST;
  const { method, parameters } = message.http;
  let { path } = message.http;
  const given = new Map(
    bindings.flatMap((b) =>
      b.type === "value" && b.value.type === "string" ? [[b.field, b.value.value]] : [],
    ),
  );
  const query: Request["query"] = [];
  for (const p of parameters) {
    const value = given.get(p.key) ?? p.default;
    if (value == null) continue;
    if (p.location === "path") path = path.replaceAll(`{${p.name}}`, value);
    else if (p.location === "query") query.push({ parameter: p.name, value });
  }
  return { method, path, query };
};

// Matches how the Core stores a path: with one leading slash.
const normalizePath = (path: string): string =>
  path === "" ? "" : `/${path.replace(/^\/+/, "")}`;

/** @returns a key that two requests share when they send the same request. */
export const requestKey = ({ method, path, query }: Request): string =>
  JSON.stringify([
    method,
    normalizePath(path),
    query.map(({ parameter, value }) => JSON.stringify([parameter, value])).sort(),
  ]);

/** A read endpoint, with the request that it sends. */
export interface StoredEndpoint extends Pick<http.ReadEndpoint, "messages"> {
  request: Request;
}

/**
 * @returns the channels that the server binds to the requests of endpoints, in the
 * form of the read properties of a device: by the key of a request and a message, then
 * by pointer. A message gets every read of its request. A read that the message binds
 * wins its pointer, else the first read of the pointer.
 */
export const storedOf = (
  { reads }: Pick<http.server.Server, "reads">,
  endpoints: StoredEndpoint[],
): Record<string, Task.ReadChannelProps> => {
  const stored: Record<string, Task.ReadChannelProps> = {};
  for (const ep of endpoints) {
    const key = requestKey(ep.request);
    const held = reads.filter(({ request }) => requestKey(request) === key);
    if (held.length === 0) continue;
    for (const { message, bindings } of ep.messages) {
      const bound = new Set(bindings.map(({ channel }) => channel));
      const channels: Record<string, channel.Key> = {};
      for (const { pointer, channel } of held)
        if (bound.has(channel)) channels[pointer] ??= channel;
      for (const { pointer, channel } of held) channels[pointer] ??= channel;
      stored[ICD.Stored.key(key, message)] = { channels };
    }
  }
  return stored;
};

/** A channel that a task reads from a pointer of the response to a request. */
export interface ReadBinding {
  request: Request;
  pointer: string;
  channel: channel.Key;
}

/** A command channel whose values set a field of the request that a task sends. */
export interface WriteBinding {
  request: Request;
  channel: channel.Key;
  field: icd.FieldKey;
}

/** @returns the address of a request, which keys the command channels of its fields. */
export const writeAddress = (method: string, path: string): string =>
  `${method} ${normalizePath(path)}`;

/**
 * @returns the command channel that the server stores for each field of a request, by
 * the address of the request and the field, joined by #.
 */
export const storedWrites = ({
  writes,
}: Pick<http.server.Server, "writes">): Record<string, channel.Key> =>
  Object.fromEntries(
    writes.flatMap(({ request, field, channel }) =>
      field == null
        ? []
        : [[`${writeAddress(request.method, request.path)}#${field}`, channel]],
    ),
  );

const readValue = ({ request, pointer, channel }: http.server.Read): string =>
  JSON.stringify([requestKey(request), pointer, channel]);

const writeValue = ({ request, channel, field }: http.server.Write): string =>
  JSON.stringify([requestKey(request), channel, field]);

const replacesRead = (stored: http.server.Read, read: http.server.Read): boolean =>
  stored.channel === read.channel ||
  (stored.pointer === read.pointer &&
    requestKey(stored.request) === requestKey(read.request));

interface Diff {
  removes: Map<string, http.server.Action>;
  inserts: http.server.Action[];
}

const stage = <B extends http.server.Read | http.server.Write>(
  diff: Diff,
  list: "reads" | "writes",
  stored: B[],
  wanted: B[],
  value: (b: B) => string,
  replaces: (stored: B, b: B) => boolean,
) => {
  for (const b of wanted) {
    const same = stored.filter((s) => replaces(s, b));
    if (same.some((s) => value(s) === value(b))) continue;
    // The key goes too, as a binding that another write stored after stored was read
    // can hold it.
    for (const key of [...same.map((s) => s.key), b.key])
      diff.removes.set(`${list}/${key}`, http.server.remove({ path: [list], key }));
    // An empty after puts the entry last, so the stored order is the task order.
    diff.inserts.push(http.server.insert({ path: [list], value: b, after: "" }));
  }
};

/**
 * Stores the bindings of a task on its server. A binding replaces the stored binding of
 * its channel. A read binding also replaces the stored read of its request and pointer,
 * and a write binding the stored write of its request and field. Only the first binding
 * of a channel, or of a request and pointer or field, counts.
 */
export const bind = async (
  client: Synnax,
  server: http.server.Server,
  reads: ReadBinding[],
  writes: WriteBinding[],
): Promise<void> => {
  const seen = new Set<string>();
  const first = (...ids: unknown[]): boolean => {
    const fresh = ids.every((id) => !seen.has(JSON.stringify(id)));
    if (fresh) ids.forEach((id) => seen.add(JSON.stringify(id)));
    return fresh;
  };
  const wantedReads = reads.flatMap(({ request, pointer, channel }) =>
    first(["read", channel], [requestKey(request), pointer])
      ? [{ key: String(channel), request, pointer, channel }]
      : [],
  );
  const wantedWrites = writes.flatMap(({ request, channel, field }) =>
    first(["write", channel], ["write", requestKey(request), field])
      ? [{ key: String(channel), request, channel, field }]
      : [],
  );
  const diff: Diff = { removes: new Map(), inserts: [] };
  stage(diff, "reads", server.reads, wantedReads, readValue, replacesRead);
  stage(
    diff,
    "writes",
    server.writes,
    wantedWrites,
    writeValue,
    (s, w) =>
      s.channel === w.channel ||
      (s.field === w.field && requestKey(s.request) === requestKey(w.request)),
  );
  const actions = [...diff.removes.values(), ...diff.inserts];
  if (actions.length > 0) await client.http.servers.dispatch(server.key, actions);
};
