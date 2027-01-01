// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/components/releases/labels.css";

import { contrast } from "@synnaxlabs/site-common/testutil/contrast";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

describe("release labels", () => {
  it.each(["breaking-changes", "no-breaking-changes"])(
    "should keep %s readable",
    async (name) => {
      const { container } = await render(
        <div className="release" style={{ background: "var(--pluto-gray-l0)" }}>
          <small className={name}>Breaking changes</small>
        </div>,
      );
      const { color } = getComputedStyle(container.querySelector("small")!);
      const { backgroundColor } = getComputedStyle(
        container.querySelector(".release")!,
      );
      expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
    },
  );
});
