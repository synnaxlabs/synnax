// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { aetherTest, renderHook } from "@/testutil";
import { Eraser } from "@/vis/eraser";
import { eraser } from "@/vis/eraser/aether";

const REGION = box.construct(10, 20, 100, 50);

const record = () => aetherTest.createRecorder(eraser.Eraser.TYPE, eraser.eraserStateZ);

describe("Eraser.use", () => {
  it("should send the region to erase", async () => {
    const { states, registry } = record();
    const { result } = renderHook(() => Eraser.use({ aetherKey: "eraser" }), {
      registry,
    });
    act(() => result.current.erase(REGION));
    await waitFor(() =>
      expect(states.at(-1)).toEqual({ region: REGION, enabled: true }),
    );
  });

  it("should turn the eraser off when enabled turns false", async () => {
    const { states, registry } = record();
    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) =>
        Eraser.use({ aetherKey: "eraser", enabled }),
      { rtl: { initialProps: { enabled: true } }, registry },
    );
    act(() => result.current.erase(REGION));
    await waitFor(() => expect(states.at(-1)?.enabled).toBe(true));
    rerender({ enabled: false });
    await waitFor(() =>
      expect(states.at(-1)).toEqual({ region: REGION, enabled: false }),
    );
  });

  it("should turn the eraser on when enabled turns true", async () => {
    const { states, registry } = record();
    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) =>
        Eraser.use({ aetherKey: "eraser", enabled }),
      { rtl: { initialProps: { enabled: false } }, registry },
    );
    act(() => result.current.erase(REGION));
    await waitFor(() => expect(states.at(-1)?.region).toEqual(REGION));
    rerender({ enabled: true });
    await waitFor(() =>
      expect(states.at(-1)).toEqual({ region: REGION, enabled: true }),
    );
  });
});
