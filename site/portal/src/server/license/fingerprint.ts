// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unique } from "@synnaxlabs/x";

// The browser imports this file, so it must not import anything that reaches the
// database.

const TOKEN = /^(2:)?[0-9a-f]{64}$/;

/** PBKDF2_PREFIX marks a scheme 2 hash in a fingerprint. A bare hash is scheme 1. */
const PBKDF2_PREFIX = "2:";

/**
 * parse reads a machine's fingerprint: the hashes a Core prints, as a comma, space, or
 * newline separated list. Returns the unique hashes in order, or throws when the list
 * is empty or holds anything that is not a lowercase SHA-256 hex digest, bare or after
 * the scheme 2 prefix.
 */
export const parse = (text: string): string[] => {
  const hashes = text
    .split(/[\s,]+/)
    .map((h) => h.trim().toLowerCase())
    .filter((h) => h.length > 0);
  if (hashes.length === 0) throw new Error("Enter the machine's fingerprint");
  const bad = hashes.find((h) => !TOKEN.test(h));
  if (bad != null) throw new Error(`"${bad}" is not part of a fingerprint`);
  return unique.unique(hashes);
};

interface Schemes {
  /** argon2id holds the scheme 1 hashes. */
  argon2id: string[];
  /** pbkdf2 holds the scheme 2 hashes, with their prefix. */
  pbkdf2: string[];
}

const split = (fingerprint: string[]): Schemes => ({
  argon2id: fingerprint.filter((h) => !h.startsWith(PBKDF2_PREFIX)),
  pbkdf2: fingerprint.filter((h) => h.startsWith(PBKDF2_PREFIX)),
});

/**
 * scheme returns the scheme of the license key a Core that sends this fingerprint
 * gets: 2 when the fingerprint holds a scheme 2 hash, else 1.
 */
export const scheme = (fingerprint: string[]): number =>
  split(fingerprint).pbkdf2.length > 0 ? 2 : 1;

export interface Binding {
  scheme: number;
  hashes: string[];
}

/**
 * bind picks the hashes a license key of the given scheme binds to. The scheme
 * defaults to the one a Core that sends this fingerprint gets. Throws when a bound
 * fingerprint holds no hash of the scheme.
 */
export const bind = (
  fingerprint: string[],
  keyScheme: number = scheme(fingerprint),
): Binding => {
  const { argon2id, pbkdf2 } = split(fingerprint);
  const hashes =
    keyScheme === 1 ? argon2id : pbkdf2.map((h) => h.slice(PBKDF2_PREFIX.length));
  // An empty list would sign a floating key for a bound machine.
  if (hashes.length === 0 && fingerprint.length > 0)
    throw new Error(`The fingerprint holds no scheme ${keyScheme} hash`);
  return { scheme: keyScheme, hashes };
};

/**
 * countAdapters counts the network adapters in a fingerprint. A Core sends one hash per
 * adapter for each scheme it implements.
 */
export const countAdapters = (fingerprint: string[]): number => {
  const { argon2id, pbkdf2 } = split(fingerprint);
  return Math.max(argon2id.length, pbkdf2.length);
};

/**
 * refresh returns the fingerprint a held seat stores after a request from its machine:
 * the request's hashes. When the request holds one scheme, the seat also keeps the
 * other scheme's hashes of each adapter that still matches, so the seat still matches
 * after the Core switches between sending one scheme and both. A Core sends both
 * schemes in the same order of adapters, which pairs the hashes of an adapter.
 */
export const refresh = (held: string[], request: string[]): string[] => {
  const old = split(held);
  const req = split(request);
  if (req.argon2id.length > 0 && req.pbkdf2.length > 0) return request;
  if (old.argon2id.length !== old.pbkdf2.length) return request;
  const kept = old.argon2id.flatMap((h, i) => {
    if (req.pbkdf2.length > 0) return req.pbkdf2.includes(old.pbkdf2[i]) ? [h] : [];
    return req.argon2id.includes(h) ? [old.pbkdf2[i]] : [];
  });
  return unique.unique([...request, ...kept]);
};

const LINK_PROTOCOLS = new Set(["http:", "https:"]);

/**
 * read parses a fingerprint pasted on its own or inside the activation link a Core
 * prints. Throws as {@link parse} does.
 */
export const read = (text: string): string[] => {
  const trimmed = text.trim();
  // A URL parser drops line breaks, so a list of hashes on lines can parse as a URL
  // whose scheme is the first hashes.
  if (!URL.canParse(trimmed)) return parse(trimmed);
  const link = new URL(trimmed);
  if (!LINK_PROTOCOLS.has(link.protocol)) return parse(trimmed);
  return parse(link.searchParams.get("fingerprint") ?? "");
};
