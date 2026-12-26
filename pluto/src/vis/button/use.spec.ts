// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import type { Control } from "@/telem/control";
import { renderHook } from "@/testutil";
import { Button } from "@/vis/button";
import { button } from "@/vis/button/aether";

describe("Button.use", () => {
  const mount = async (mode: Button.Mode) => {
    const sink = telemTest.sink<boolean>();
    const spec = telemTest.booleanSinkSpec(sink);
    let open = true;
    const guard: Control.Parts.Guard =
      (send) =>
      (...args) => {
        if (open) send(...args);
        return open;
      };
    const { result } = renderHook(
      () => Button.use({ aetherKey: "button", sink: spec, mode, guard }),
      { registry: button.REGISTRY },
    );
    const call = async (handler: keyof Button.UseReturn): Promise<void> =>
      await act(async () => result.current[handler]());
    await act(async () => {});
    return {
      call,
      sent: () => sink.values,
      setOpen: (v: boolean) => {
        open = v;
      },
    };
  };

  it("should send nothing while the guard stops commands", async () => {
    const { call, sent, setOpen } = await mount("fire");
    setOpen(false);
    await call("onClick");
    expect(sent()).toEqual([]);
    setOpen(true);
    await call("onClick");
    expect(sent()).toEqual([true]);
  });

  it("should release a press that went out, also when the guard stops commands", async () => {
    const { call, sent, setOpen } = await mount("momentary");
    await call("onMouseDown");
    setOpen(false);
    await call("onMouseUp");
    expect(sent()).toEqual([true, false]);
  });

  it("should not release a press that did not go out", async () => {
    const { call, sent, setOpen } = await mount("momentary");
    setOpen(false);
    await call("onMouseDown");
    setOpen(true);
    await call("onMouseUp");
    expect(sent()).toEqual([]);
  });
});
