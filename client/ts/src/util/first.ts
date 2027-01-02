// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { UnexpectedError } from "@/errors";

/**
 * @returns the first of records that must hold one, such as the reply to a create of
 * one record.
 * @param name - The name of the record type, such as "range".
 * @throws {UnexpectedError} if records is empty.
 */
export const requireFirst = <R extends object>(
  name: string,
  records: readonly R[],
): R => {
  const first = records.at(0);
  if (first == null) throw new UnexpectedError(`Expected one ${name}, but found none`);
  return first;
};
