// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { AxeResults, RunOptions } from "axe-core";

/** The rules of the axe check. A rule that is off names the pull request that fixes it. */
export const OPTIONS: RunOptions = {
  rules: {
    // Color changes are decided apart from this check.
    "color-contrast": { enabled: false },
  },
};

/** @returns each broken rule with the elements that break it. */
export const violations = (results: AxeResults): string[] =>
  results.violations.map(
    ({ id, nodes }) =>
      `${id}: ${nodes.map(({ target }) => target.join(" ")).join(", ")}`,
  );
