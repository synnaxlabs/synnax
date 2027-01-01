// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@synnaxlabs/site-common/lostSignal.css";

import { Button } from "@synnaxlabs/lyra/button";
import { contrast } from "@synnaxlabs/site-common/testutil/contrast";
import type { CSSProperties } from "react";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

// The website keeps this gray for muted text. The docs set a darker one in light.
const WEBSITE = { "--site-muted-color": "var(--pluto-gray-l8)" } as CSSProperties;

describe("lost signal", () => {
  it("should keep the Live button readable on a paused plot", async () => {
    const { container } = await render(
      <figure className="lost-signal lost-signal--paused" style={WEBSITE}>
        <Button.Button variant="outlined" size="small" className="lost-signal__live">
          Live
        </Button.Button>
      </figure>,
    );
    const { color, backgroundColor } = getComputedStyle(
      container.querySelector("button")!,
    );
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
