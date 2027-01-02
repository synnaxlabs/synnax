// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ValidationError } from "@/errors";

/**
 * @param kind - The word for the record in the error, such as "project".
 * @returns the key of a record that a caller passed to name one in the Core.
 * @throws {ValidationError} if the record has no key, or has 0, the key of a channel
 * that was not created. Read the key before a schema gives it a default.
 */
export const keyOf = <K>(
  kind: string,
  { key, name, handle = "" }: { key?: K; name: string; handle?: string },
): NonNullable<K> => {
  if (key != null && key !== 0) return key;
  throw new ValidationError(
    `${kind} "${name === "" ? handle : name}" has no key, so it names no ${kind} in the Core. Use the one that create or retrieve returns.`,
  );
};
