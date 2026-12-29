// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { T0 } from "@/feature/lineplot/t0";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";

const START = new TimeStamp(1_734_567_890_123_456_789n);
const RANGE = new TimeRange(START, START.add(TimeSpan.seconds(10)));
const VALUE = START.add(TimeSpan.seconds(5));

const openSetT0 = async () => {
  const handle = await renderModalOpener(T0.useSetModal, [
    { name: "Test 1", timeRange: RANGE, value: VALUE },
  ]);
  await screen.findByText("Set T0 of Test 1");
  return handle;
};

describe("T0.useSetModal", () => {
  it("should return the T0 on save", async () => {
    const { result } = await openSetT0();
    fireEvent.click(findButton("Save"));
    expect((await result())?.valueOf()).toBe(VALUE.valueOf());
  });

  it("should return nothing on cancel", async () => {
    const { result } = await openSetT0();
    fireEvent.click(findButton("Cancel"));
    await expect(result()).resolves.toBeNull();
  });

  it("should keep the nanoseconds of the T0 the user picks", async () => {
    const { result } = await openSetT0();
    const trigger = document.querySelector(".lyra-time-editor__trigger");
    if (trigger == null) throw new Error("no time editor trigger");
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByText("Parent start"));
    fireEvent.click(findButton("Save"));
    expect((await result())?.valueOf()).toBe(START.valueOf());
  });
});
