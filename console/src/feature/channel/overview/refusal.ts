// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";

export type Field = "name" | "description" | "dataType";

const FIELDS: Record<string, Field> = {
  name: "name",
  description: "description",
  data_type: "dataType",
};

/**
 * @returns the field that shows a value that the Core refused, with the text that the
 * form of a new channel shows there, or null when error names no field.
 */
export const refusedField = (error: unknown): [Field, string] | null => {
  if (!PathError.matchExact(error)) return null;
  // The path of a rename starts with the place of the channel in the request.
  const field = FIELDS[error.path.at(-1) ?? ""];
  return field == null ? null : [field, Flux.refusalText(field, error.error.message)];
};
