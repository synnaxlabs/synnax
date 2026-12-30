// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";

const ERROR = /^(?:\d+:\d+ )?error(?: \[\w+\])?: /;
const NOTE = /^ {2}(?:\d+:\d+ )?note: /;

/**
 * Builds the text that an expression field shows for the compile errors of the Core:
 * the first error and its notes, without the position and the code. The editor marks
 * the position of every error.
 * @returns null when the message holds no compile error.
 */
export const expressionRefusal = (message: string): string | null => {
  const lines = message.split("\n");
  const start = lines.findIndex((line) => ERROR.test(line));
  if (start === -1) return null;
  const sentences = [lines[start].replace(ERROR, "")];
  for (const line of lines.slice(start + 1)) {
    if (!NOTE.test(line)) break;
    sentences.push(line.replace(NOTE, ""));
  }
  return sentences.map(strings.startSentence).join(". ");
};
