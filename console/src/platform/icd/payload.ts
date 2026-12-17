// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import type { payload } from "@synnaxlabs/x";

import { createMatch } from "@/platform/icd/Match";

/** @returns an empty payload of the format, with no fields. */
export const createPayload = (format: payload.Format): icd.Payload =>
  icd.payloadZ.parse({ format });

/**
 * @returns an empty payload for a new message that reads the same stream as siblings.
 * It takes the format and delimiter of the first sibling and the match rule of the
 * first JSON sibling that has one, else it is an empty payload of format. A sibling
 * whose delimiter is empty, as while a user edits it, gives the default delimiter.
 */
export const createSiblingPayload = (
  siblings: icd.Payload[],
  format: payload.Format,
): icd.Payload => {
  const [first] = siblings;
  if (first?.format === "text")
    return icd.payloadZ.parse({
      format: "text",
      delimiter: first.delimiter === "" ? undefined : first.delimiter,
    });
  if ((first?.format ?? format) !== "json")
    return createPayload(first?.format ?? format);
  const rule = siblings.find((p) => p.format === "json" && p.match != null);
  const match = rule?.format === "json" ? rule.match : undefined;
  const pointer = match?.type === "present" ? "" : (match?.pointer ?? "");
  return {
    format: "json",
    match: createMatch(match?.type ?? "string", pointer),
    fields: [],
  };
};

/** The kind that a task tree shows for a message of each format. */
export const FORMAT_KINDS: Record<payload.Format, string> = {
  json: "JSON",
  text: "TEXT",
  binary: "BINARY",
};
