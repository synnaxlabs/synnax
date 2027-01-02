// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";
import "@/styles/portal.css";

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { HASH_A } from "@/server/license/testutil";
import { Desktop } from "@/ui/desktop";

const EMAIL = "a.very.long.address.that.does.not.fit@mail.example.com";
const MACHINE = "Qualification test stand number four, north building";

describe("Desktop.Link", () => {
  afterEach(cleanup);

  it.each([EMAIL, MACHINE])("should show all of %s on a phone", async (value) => {
    await page.viewport(390, 844);
    render(
      <Desktop.Link
        state="state"
        fingerprint={[HASH_A]}
        name={MACHINE}
        email={EMAIL}
        problem={null}
        consent="notice"
      />,
    );
    const el = screen.getByText(value);
    expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
  });
});
