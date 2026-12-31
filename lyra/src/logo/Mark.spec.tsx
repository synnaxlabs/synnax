// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logo } from "@/logo";

describe("Logo.Mark", () => {
  it("should hold the Synnax icon", () => {
    const { container } = render(<Logo.Mark />);
    expect(container.querySelector("svg.synnax-logo--icon")).not.toBeNull();
  });

  it("should hold its children in place of the icon", () => {
    const { container, getByText } = render(<Logo.Mark>!</Logo.Mark>);
    expect(getByText("!")).toBeTruthy();
    expect(container.querySelector("svg")).toBeNull();
  });
});
