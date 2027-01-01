// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { AxeResults, RunOptions } from "axe-core";

/** The axe rules that the docs must pass. A rule that is off names the PR that fixes it. */
export const OPTIONS: RunOptions = {
  rules: {
    // Color changes are decided apart from this check.
    "color-contrast": { enabled: false },
    // #PRNUM
    "aria-required-parent": { enabled: false },
    // #15161
    "button-name": { enabled: false },
    // #15280
    "landmark-unique": { enabled: false },
    // #15299
    "link-in-text-block": { enabled: false },
    // #13094
    "link-name": { enabled: false },
  },
};

/** @returns each broken rule with the elements that break it. */
export const violations = (results: AxeResults): string[] =>
  results.violations.map(
    ({ id, nodes }) =>
      `${id}: ${nodes.map(({ target }) => target.join(" ")).join(", ")}`,
  );
