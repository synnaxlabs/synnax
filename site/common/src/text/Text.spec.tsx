// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { Text } from "@synnaxlabs/site-common/text";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

describe("Text", () => {
  it("should name the anchor of a heading for screen readers", () => {
    const Heading = Text.factory({ level: "h2", includeAnchor: true });
    render(<Heading id="errors">Errors</Heading>);
    const link = screen.getByRole("link", { name: "Link to this section" });
    expect(link.getAttribute("href")).toBe("#errors");
  });
});
