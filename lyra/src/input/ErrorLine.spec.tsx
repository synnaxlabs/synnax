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

import { Input } from "@/input";

const status = (
  id: string,
  variant: Input.FieldStatus["variant"],
): Input.FieldStatus => ({ id, name: id, variant, message: `${variant} text` });

describe("Input.ErrorLine", () => {
  it("should show the first error before a warning and count the others", () => {
    const { container } = render(
      <Input.ErrorLine
        statuses={[
          status("a", "warning"),
          status("b", "error"),
          status("c", "error"),
          status("d", "warning"),
        ]}
      />,
    );
    const line = container.querySelector("[aria-live]");
    expect(line?.textContent).toBe("b: error text(1 more error, 2 more warnings)");
  });

  it("should keep an empty line in place while nothing is wrong", () => {
    const { container } = render(
      <Input.ErrorLine statuses={[status("a", "success")]} />,
    );
    expect(container.querySelector("[aria-live]")?.childElementCount).toBe(0);
  });
});
