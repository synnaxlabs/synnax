// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { blend, contrast } from "@synnaxlabs/site-common/testutil/contrast";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { Edition } from "@/components/edition";

describe("Badge", () => {
  it("should keep the name of the Enterprise edition readable on its tint", async () => {
    const { container } = await render(
      <div style={{ background: "var(--pluto-gray-l0)" }}>
        <Edition.Badge edition="enterprise" />
      </div>,
    );
    const page = getComputedStyle(container.querySelector("div")!).backgroundColor;
    const { color, backgroundColor } = getComputedStyle(
      container.querySelector(".edition-badge")!,
    );
    expect(contrast(color, blend(page, backgroundColor))).toBeGreaterThanOrEqual(4.5);
  });
});
