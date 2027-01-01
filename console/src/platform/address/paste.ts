// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { net, strings } from "@synnaxlabs/x";
import type { ClipboardEvent } from "react";

/** The parts of an address that a person pasted. */
export interface Pasted {
  /** The scheme of a URL, such as "mqtts", or null for a bare host and port. */
  scheme: string | null;
  /** Has no port when the text names none. */
  address: net.Address;
  /** The path of a URL. Empty for the root. */
  path: string;
  /** The parts of a URL that an address never takes, such as "login". */
  rest: string[];
}

const URL_TEXT = /^([a-z][a-z\d+.-]*):\/\/(\S+)$/i;

const HOST_AND_PORT = /^(?:\[[^\]\s]+\]|[^\s:/?#@[\]]+):\d{1,5}$/;

// For a scheme that it knows, such as http, URL drops the default port and rewrites the
// host. Every address parses under tcp, which it does not know.
const parse = (address: string): URL | null => {
  try {
    return new URL(`tcp://${address}`);
  } catch {
    return null;
  }
};

const parsePasted = (text: string, schemes: readonly string[]): Pasted | null => {
  const trimmed = text.trim();
  const match = URL_TEXT.exec(trimmed);
  const scheme = match == null ? null : match[1].toLowerCase();
  if (scheme == null ? !HOST_AND_PORT.test(trimmed) : !schemes.includes(scheme))
    return null;
  const url = parse(match == null ? trimmed : match[2]);
  if (url == null) return null;
  const address: net.Address = { host: url.hostname.replace(/^\[|\]$/g, "") };
  if (url.port !== "") address.port = Number(url.port);
  if (!net.addressZ.safeParse(address).success) return null;
  const rest: string[] = [];
  if (url.username !== "" || url.password !== "") rest.push("login");
  if (url.search !== "") rest.push("query");
  if (url.hash !== "") rest.push("fragment");
  return {
    scheme,
    address,
    path: url.pathname === "/" ? "" : url.pathname,
    rest,
  };
};

/**
 * Splits the text that a person pastes into a host input, and keeps the input from
 * taking it.
 * @param schemes - The URL schemes that the address takes. Empty by default, which
 * splits only a host with a port.
 * @returns null for any other text, which the input takes as it is.
 */
export const splitPaste = (
  e: ClipboardEvent<HTMLInputElement>,
  schemes: readonly string[] = [],
): Pasted | null => {
  const pasted = parsePasted(e.clipboardData.getData("text/plain"), schemes);
  if (pasted != null) e.preventDefault();
  return pasted;
};

/** @returns the sentence that says which parts of a pasted URL no field took. */
export const describeLeftOut = (parts: string[]): string =>
  `Left out the ${strings.naturalLanguageJoin(parts)} of the URL`;
