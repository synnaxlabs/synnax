// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";

// A name such as `nginx.exe` or `core.json` keeps its first letter.
const STARTS_WITH_WORD = /^[a-z]+(?=[\s,:;]|$)/;
const ENDED = /[.!?]$|^$/;

/** @returns the text of an error with the first letter of a sentence. */
export const startSentence = (error: string): string => {
  const text = error.trim();
  return STARTS_WITH_WORD.test(text) ? strings.capitalize(text) : text;
};

/** @returns the text of an error, from the Core or the system, as a sentence. */
export const toSentence = (error: string): string => {
  const text = startSentence(error);
  return ENDED.test(text) ? text : `${text}.`;
};
