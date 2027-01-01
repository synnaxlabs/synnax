// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";

/** The parts of an address that a person pasted. */
export interface Pasted {
  /** The scheme of a URL, such as "mqtts", or null for a bare host and port. */
  scheme: string | null;
  host: string;
  /** Absent when the text names no port. */
  port?: number;
  /** The path of a URL. Empty for the root. */
  path: string;
  /** The parts of a URL that an address never takes, such as "login". */
  rest: string[];
}

const BARE = /^(?:\[[^\]\s]+\]|[^\s:/?#@[\]]+):\d{1,5}$/;

const parse = (text: string): URL | null => {
  try {
    return new URL(text);
  } catch {
    return null;
  }
};

/**
 * Splits a pasted URL, or a host with a port, into the parts of an address.
 * @param schemes - The URL schemes that the address takes.
 * @returns null for any other text, which the host input takes as it is.
 */
export const parsePasted = (
  text: string,
  schemes: readonly string[],
): Pasted | null => {
  const trimmed = text.trim();
  const bare = BARE.test(trimmed);
  const url = parse(bare ? `tcp://${trimmed}` : trimmed);
  if (url == null || url.hostname === "" || url.port === "0") return null;
  const scheme = url.protocol.slice(0, -1);
  if (!bare && !schemes.includes(scheme)) return null;
  const rest: string[] = [];
  if (url.username !== "" || url.password !== "") rest.push("login");
  if (url.search !== "") rest.push("query");
  return {
    scheme: bare ? null : scheme,
    host: url.hostname.replace(/^\[|\]$/g, ""),
    port: url.port === "" ? undefined : Number(url.port),
    path: url.pathname === "/" ? "" : url.pathname,
    rest,
  };
};

/** @returns the sentence that says which parts of a pasted URL no field took. */
export const describeLeftOut = (parts: string[]): string =>
  `Left out the ${strings.naturalLanguageJoin(parts)} of the URL.`;
