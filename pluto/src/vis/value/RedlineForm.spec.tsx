// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, deep } from "@synnaxlabs/x";
import { fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Color } from "@/color";
import { createAsyncSynnaxWrapper, createSynnaxWrapper, renderForm } from "@/testutil";
import { Value } from "@/vis/value";

const client = createTestClient();

const schema = z.object({ redline: color.scaleZ });
const path = deep.path<z.infer<typeof schema>>();

describe("Value.RedlineForm", () => {
  it("should color the band after warning and error with the first series color", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { result } = renderHook(() => Color.useSeriesValues(), { wrapper });
    await waitFor(() => expect(result.current.length).toBeGreaterThan(0));
    const { value } = renderForm(
      <Value.RedlineForm path={path.redline} />,
      { redline: { bands: [], smooth: false } },
      schema,
      wrapper,
    );
    const add = screen.getByRole("button", { name: "Add band" });
    for (let i = 0; i < 3; i++) fireEvent.click(add);
    await waitFor(() => {
      const bands = color.scaleZ.shape.bands.parse(value(path.redline.bands));
      expect(bands).toHaveLength(3);
      expect(color.equals(bands[2].color, result.current[0])).toBe(true);
    });
  });

  it("should mark a band as normal only where a strip shows the bands", () => {
    const wrapper = createSynnaxWrapper({ client: null });
    const initial = { redline: { bands: [], smooth: false } };
    const table = renderForm(
      <Value.RedlineForm path={path.redline} />,
      initial,
      schema,
      wrapper,
    );
    fireEvent.click(screen.getByRole("button", { name: "Add band" }));
    expect(screen.queryByRole("button", { name: "Normal" })).toBeNull();
    table.unmount();
    const { value } = renderForm(
      <Value.RedlineForm path={path.redline} strip />,
      initial,
      schema,
      wrapper,
    );
    fireEvent.click(screen.getByRole("button", { name: "Add band" }));
    const [added] = color.scaleZ.shape.bands.parse(value(path.redline.bands));
    expect(added.normal).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Normal" }));
    const [marked] = color.scaleZ.shape.bands.parse(value(path.redline.bands));
    expect(marked).toEqual({ ...added, normal: true });
  });

  it.each([
    [undefined, 1],
    [true, 0],
  ])("should show the fill below the bands unless a strip does", (strip, count) => {
    renderForm(
      <Value.RedlineForm path={path.redline} strip={strip} />,
      { redline: { bands: [], smooth: false } },
      schema,
      createSynnaxWrapper({ client: null }),
    );
    expect(screen.queryAllByText("All values")).toHaveLength(count);
  });
});
