// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { AddCountControl } from "@/table/AddCountControl";

describe("AddCountControl", () => {
  it("should add a whole number of rows when the user types a fraction", () => {
    const onAdd = vi.fn();
    const c = render(<AddCountControl resourceName="row" onAdd={onAdd} />);
    const input = c.getByRole("textbox");
    fireEvent.change(input, { target: { value: "2.4" } });
    fireEvent.blur(input);
    fireEvent.click(c.getByRole("button"));
    expect(onAdd).toHaveBeenCalledWith(2);
  });
});
