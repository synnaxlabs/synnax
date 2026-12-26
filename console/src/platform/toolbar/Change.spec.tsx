// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Toolbar } from "@/platform/toolbar";

const renderChange = (changing: boolean) => {
  const onChangingChange = vi.fn();
  render(
    <Toolbar.Change
      noun="cell type"
      name="Readout"
      changing={changing}
      onChangingChange={onChangingChange}
    >
      <button>Edit</button>
    </Toolbar.Change>,
  );
  return onChangingChange;
};

describe("Toolbar.Change", () => {
  it("should name the selection and start a change", () => {
    const onChangingChange = renderChange(false);
    expect(screen.getByText("Cell type")).toBeDefined();
    expect(screen.getByText("Readout")).toBeDefined();
    expect(screen.getByText("Edit")).toBeDefined();
    fireEvent.click(screen.getByRole("button", { name: "Change cell type" }));
    expect(onChangingChange).toHaveBeenCalledExactlyOnceWith(true);
  });

  it("should say what a click does during a change, and cancel it", () => {
    const onChangingChange = renderChange(true);
    expect(screen.getByText("Changing Readout")).toBeDefined();
    expect(screen.getByText("Click a cell type to change to it")).toBeDefined();
    expect(screen.queryByText("Edit")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Cancel cell type change" }));
    expect(onChangingChange).toHaveBeenCalledExactlyOnceWith(false);
  });
});
