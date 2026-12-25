// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { describe, expect, it, vi } from "vitest";

import { Cell } from "@/table/cells";

describe("ChangeVariant", () => {
  it("should list every variant when opened", async () => {
    const c = await renderThemed(
      <Cell.ChangeVariant value="text" onChange={vi.fn()} />,
    );
    await clickInPage(c.getByLabelText("Change cell type"));
    await expect.element(c.getByRole("option", { name: "Text" })).toBeInTheDocument();
    await expect
      .element(c.getByRole("option", { name: "Readout" }))
      .toBeInTheDocument();
  });

  it("should call onChange with the picked variant", async () => {
    const onChange = vi.fn();
    const c = await renderThemed(
      <Cell.ChangeVariant value="text" onChange={onChange} />,
    );
    await clickInPage(c.getByLabelText("Change cell type"));
    await clickInPage(c.getByText("Readout"));
    expect(onChange).toHaveBeenCalledWith("readout", expect.anything());
  });
});
