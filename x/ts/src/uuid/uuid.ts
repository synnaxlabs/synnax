// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NIL, parse, stringify, v4 as uuid, v5 } from "uuid";

/**
 * Creates a random version 4 UUID from a cryptographically secure random number
 * generator.
 *
 * @returns A new UUID v4 string in the format 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'
 * where x is any hexadecimal digit and y is one of 8, 9, A, or B.
 *
 * @example
 * const id = create(); // Returns something like "123e4567-e89b-12d3-a456-426614174000"
 */
export const create = (): string => uuid();

/**
 * Derives a name-based UUID (version 5) from a name within a namespace. The same name
 * and namespace always produce the same UUID.
 *
 * @param name - The name to derive the UUID from.
 * @param namespace - The namespace UUID the name belongs to.
 * @returns A UUID v5 string.
 */
export const fromName = (name: string, namespace: string): string =>
  v5(name, namespace);

/**
 * Parses a UUID string from the 16 bytes at offset in bytes.
 * @param bytes - The byte array containing the UUID. Must be at least 16 bytes long.
 * @returns A UUID string in the format 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'
 * @throws {Error} If the byte array is less than 16 bytes long (accounting for offset)
 *
 * @example
 * const bytes = new Uint8Array([
 *   0x12, 0x3e, 0x45, 0x67, 0xe8, 0x9b, 0x12, 0xd3,
 *   0xa4, 0x56, 0x42, 0x66, 0x14, 0x17, 0x40, 0x00
 * ]);
 * const uuid = fromBytes(bytes); // Returns "123e4567-e89b-12d3-a456-426614174000"
 */
export const fromBytes = (bytes: Uint8Array, offset?: number): string =>
  stringify(bytes, offset);

/**
 * Converts a UUID string to its 16 bytes.
 * @param id - A UUID string in the format 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'.
 * @throws {TypeError} If id is not a valid UUID.
 */
export const toBytes = (id: string): Uint8Array => parse(id);

/** The zero value for a UUID - 00000000-0000-0000-0000-000000000000 */
export const ZERO = NIL;
