// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import type { http as xhttp } from "@synnaxlabs/x";

/** A request that a task sends to a server. */
export interface Request {
  method: xhttp.Method;
  path: string;
  query: xhttp.QueryParam[];
}

const NO_REQUEST: Request = { method: "GET", path: "", query: [] };

// The bytes other than letters and digits that one path segment holds as they are.
const SEGMENT_MARKS = new Set(Array.from("-._~!$&'()*+,;=:@", (c) => c.charCodeAt(0)));

const isKept = (byte: number): boolean =>
  (byte >= 0x30 && byte <= 0x39) ||
  (byte >= 0x41 && byte <= 0x5a) ||
  (byte >= 0x61 && byte <= 0x7a) ||
  SEGMENT_MARKS.has(byte);

/**
 * @returns value as one segment of a URL path, as the Driver encodes it: each UTF-8
 * byte other than a letter, a digit, or a segment mark becomes %XX.
 */
const encodeSegment = (value: string): string =>
  Array.from(new TextEncoder().encode(value), (byte) =>
    isKept(byte)
      ? String.fromCharCode(byte)
      : `%${byte.toString(16).toUpperCase().padStart(2, "0")}`,
  ).join("");

/**
 * @returns path with each {name} that names a value of segments in place of the value
 * as one path segment, as the Driver fills it, from each { to the next }. Any other
 * {name} stays.
 */
const fillPath = (path: string, segments: Map<string, string>): string => {
  let out = "";
  let rest = path;
  for (;;) {
    const open = rest.indexOf("{");
    const closing = open < 0 ? -1 : rest.indexOf("}", open + 1);
    if (closing < 0) break;
    const value = segments.get(rest.slice(open + 1, closing));
    out +=
      rest.slice(0, open) +
      (value == null ? rest.slice(open, closing + 1) : encodeSegment(value));
    rest = rest.slice(closing + 1);
  }
  return out + rest;
};

/**
 * @returns the request that message sends with bindings, as the Core keys it: its
 * method, its path with each {name} that names a path parameter filled by fillPath,
 * and each query parameter that has a value, in order. A parameter takes the string
 * value of its binding, else its default, and a parameter with neither is left out. A
 * message with no HTTP request, or no message, sends a GET request with an empty path.
 */
export const requestOf = (
  message: Pick<icd.Message, "http"> | undefined,
  bindings: icd.WriteBinding[] = [],
): Request => {
  if (message?.http == null) return NO_REQUEST;
  const { method, path, parameters } = message.http;
  const given = new Map(
    bindings.flatMap((b) =>
      b.type === "value" && b.value.type === "string" ? [[b.field, b.value.value]] : [],
    ),
  );
  const segments = new Map<string, string>();
  const query: Request["query"] = [];
  for (const p of parameters) {
    const value = given.get(p.key) ?? p.default;
    if (value == null) continue;
    if (p.location === "path") segments.set(p.name, value);
    else if (p.location === "query") query.push({ parameter: p.name, value });
  }
  return { method, path: fillPath(path, segments), query };
};
