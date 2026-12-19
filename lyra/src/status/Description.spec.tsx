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

import { Status } from "@/status";

describe("Description", () => {
  it("should render a span in backticks as code in flowing text", () => {
    const c = render(<Status.Description>Run `synnax start` now.</Status.Description>);
    const code = c.getByText("synnax start");
    expect(code.tagName).toBe("CODE");
    expect(code.parentElement?.className).toContain("lyra-text--flow");
    expect(code.parentElement?.textContent).toBe("Run synnax start now.");
  });

  it("should render a description with no code as plain text", () => {
    const c = render(<Status.Description>Disk is full.</Status.Description>);
    const el = c.getByText("Disk is full.");
    expect(el.querySelector("code")).toBeNull();
    expect(el.className).not.toContain("lyra-text--flow");
  });

  it("should keep flow when the caller asks for it", () => {
    const c = render(<Status.Description flow>Disk is full.</Status.Description>);
    expect(c.getByText("Disk is full.").className).toContain("lyra-text--flow");
  });

  it("should pass its props to the text", () => {
    const c = render(
      <Status.Description el="span" level="small" className="extra">
        Set `PATH`.
      </Status.Description>,
    );
    const el = c.getByText("PATH").parentElement;
    expect(el?.tagName).toBe("SPAN");
    expect(el?.className).toContain("lyra-text--small");
    expect(el?.className).toContain("extra");
  });
});
