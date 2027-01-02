// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Enterprise } from "@/ui/Enterprise";

describe("Enterprise", () => {
  afterEach(cleanup);

  it("should link to the contact page of the website", () => {
    render(<Enterprise />);
    const link = screen.getByText("Talk to us").closest("a");
    expect(link?.getAttribute("href")).toBe("https://www.synnaxlabs.com/contact");
  });
});
