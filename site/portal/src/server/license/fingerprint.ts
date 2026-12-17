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

export interface Binding {
  scheme: number;
  hashes: string[];
}

/**
 * bind picks the hashes a license key binds to. A Core that sends scheme 2 hashes gets
 * a scheme 2 key, and a Core that sends only scheme 1 hashes gets a scheme 1 key.
 */
export const bind = (fingerprint: string[]): Binding => {
  const pbkdf2 = fingerprint
    .filter((h) => h.startsWith(PBKDF2_PREFIX))
    .map((h) => h.slice(PBKDF2_PREFIX.length));
  if (pbkdf2.length > 0) return { scheme: 2, hashes: pbkdf2 };
  return { scheme: 1, hashes: fingerprint };
};

/**
 * countAdapters counts the network adapters in a fingerprint. A Core sends one hash per
 * adapter for each scheme it implements.
 */
export const countAdapters = (fingerprint: string[]): number => {
  const pbkdf2 = fingerprint.filter((h) => h.startsWith(PBKDF2_PREFIX)).length;
  return Math.max(pbkdf2, fingerprint.length - pbkdf2);
};

/**
 * read parses a fingerprint pasted on its own or inside the activation link a Core
 * prints. Throws as {@link parse} does.
 */
export const read = (text: string): string[] => {
  const trimmed = text.trim();
  if (!URL.canParse(trimmed)) return parse(trimmed);
  return parse(new URL(trimmed).searchParams.get("fingerprint") ?? "");
};
