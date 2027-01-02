// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { treatment } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import source from "@/components/layout/NotFound.astro?raw";
import { AstroStyle } from "@/testutil/AstroStyle";

describe("NotFound", () => {
  it("should show the address of a similar page in the text font", async () => {
    const { getByText } = await render(
      <>
        <AstroStyle source={source} />
        <a href="/reference/channels" className="not-found__page">
          <span className="not-found__route">/reference/channels</span>
        </a>
      </>,
    );
    expect(treatment(getByText("/reference/channels").element())).toBe("prose");
  });
});
