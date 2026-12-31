// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import stylelint from "stylelint";
import { describe, expect, it } from "vitest";

import config from "./index.ts";

describe("config", () => {
  describe("selector-disallowed-list", () => {
    const RULE = "selector-disallowed-list";

    const lint = async (selector: string): Promise<string[]> => {
      const { results } = await stylelint.lint({
        code: `.a { ${selector} { color: red; } }`,
        config: { rules: { [RULE]: config.rules?.[RULE] } },
      });
      return results[0].warnings.map((w) => w.text);
    };

    it.each([
      "& tr > :nth-last-child(2)",
      // Under a list of selectors, & stands for an :is().
      "&:last-of-type",
      "& :nth-last-of-type(2)",
      "& > :last-of-type",
      "& > :only-of-type",
      "& > *:nth-last-child(2)",
      "& > :hover:nth-last-child(2)",
      "& > :not(:last-of-type)",
      "& > :is(th, td):nth-last-child(2)",
      "& > .b, :nth-last-child(2)",
      "& > * + *",
      "& > * + *:not(.b)",
      "& > * + *, .b",
    ])("should reject %s", async (selector) => {
      expect(await lint(selector)).toEqual([
        "Name an element or a class before this pseudo-class, not :is(), and write " +
          `* + * as :where(:not(:first-child)) (${RULE})`,
      ]);
    });

    it.each([
      "& td:nth-last-child(2)",
      "& .b:last-of-type",
      "& .b:not(:last-of-type)",
      "& > :last-child",
      "& > :only-child",
      "& > :nth-child(2)",
      "& > :where(:not(:first-child))",
      "& > .b + *",
    ])("should accept %s", async (selector) => {
      expect(await lint(selector)).toEqual([]);
    });
  });
});
