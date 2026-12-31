// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { treatment } from "@synnaxlabs/lyra/styletest";
import source from "@synnaxlabs/site-common/text/Step.astro?raw";
import { expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { AstroStyle } from "@/testutil/AstroStyle";

it("should show a step label in the text font", async () => {
  const { getByText } = await render(
    <h2>
      <AstroStyle source={source} />
      <span className="step-label">Step 1</span>
    </h2>,
  );
  expect(treatment(getByText("Step 1").element())).toBe("prose");
});
