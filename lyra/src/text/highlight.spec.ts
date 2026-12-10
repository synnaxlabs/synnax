// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Text } from "@/text";

// The vectors are shared with the Core search index, so a result shows the words that
// made it match. The canonical copy lives in x/testdata/search.
import vectors from "../../../x/testdata/search/vectors.json";

describe("firstMatch", () => {
  it.each(vectors.cases)("should match $name", ({ text, term, match }) => {
    const at = Text.firstMatch(text, term);
    if (match == null) expect(at).toBe(-1);
    else expect(text.slice(at, at + match.length)).toBe(match);
  });
});
