// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const UNESCAPES: Record<string, string> = {
  "&amp;": "&",
  "&#38;": "&",
  "&lt;": "<",
  "&#60;": "<",
  "&gt;": ">",
  "&#62;": ">",
  "&apos;": "'",
  "&#39;": "'",
  "&quot;": '"',
  "&#34;": '"',
};

/** Reverses `strings.escapeHTML`. Leaves other entities as they are. */
export const unescapeHTML = (text: string): string =>
  text.replace(
    /&(?:amp|#38|lt|#60|gt|#62|apos|#39|quot|#34);/g,
    (e) => UNESCAPES[e] ?? e,
  );
