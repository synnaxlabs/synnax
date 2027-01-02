// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { Button } from "@/vis/button";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const COMMAND = 1;

const PROPS: Button.UseWaitProps = {
  aetherKey: "button-command",
  commandChannel: COMMAND,
  stateChannel: 2,
  deleted: false,
  mode: "fire",
  lost: false,
  on: false,
  received: true,
};

describe("Button.useWait", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  const mount = async (initial: Partial<Button.UseWaitProps> = {}) => {
    const { sources, factory } = TelemTest.createChannels();
    let props = { ...PROPS, ...initial };
    const { result, rerender } = renderHook(
      (p: Button.UseWaitProps) => Button.useWait(p),
      {
        initialProps: props,
        wrapper: createSynnaxWrapper({
          client: null,
          additionalRegistry: stateIndicator.REGISTRY,
          telemFactories: [factory],
        }),
      },
    );
    await act(async () => {});
    return {
      sources,
      phase: () => result.current.wait,
      press: () => act(() => result.current.onPress()),
      release: () => act(() => result.current.onRelease()),
      update: async (next: Partial<Button.UseWaitProps>) => {
        props = { ...props, ...next };
        await act(async () => rerender(props));
      },
      command: async (value: number) =>
        await act(async () => sources.get(COMMAND)?.setValue(value)),
      advance: async (ms: number) =>
        await act(async () => {
          await vi.advanceTimersByTimeAsync(ms);
        }),
    };
  };

  it("should wait for a state that is on", async () => {
    const h = await mount();
    h.press();
    await h.advance(200);
    expect(h.phase()).toBe("waiting");
    await h.update({ on: true });
    expect(h.phase()).toBe("idle");
  });

  it("should wait for nothing when its state channel is deleted", async () => {
    const h = await mount({ deleted: true });
    h.press();
    await h.advance(200);
    expect(h.phase()).toBe("idle");
    await h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should end when its state channel is deleted", async () => {
    const h = await mount();
    h.press();
    await h.advance(200);
    expect(h.phase()).toBe("waiting");
    await h.update({ deleted: true });
    expect(h.phase()).toBe("idle");
    await h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should say that the device did not respond, until it does", async () => {
    const h = await mount();
    h.press();
    await h.advance(5000);
    expect(h.phase()).toBe("unapplied");
    await h.update({ on: true });
    expect(h.phase()).toBe("idle");
  });

  it("should wait for nothing and read nothing with no state channel", async () => {
    const h = await mount({ stateChannel: 0 });
    expect(h.sources.has(COMMAND)).toBe(false);
    h.press();
    await h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should end when a momentary press ends", async () => {
    const h = await mount({ mode: "momentary" });
    h.press();
    await h.advance(1000);
    expect(h.phase()).toBe("waiting");
    h.release();
    expect(h.phase()).toBe("idle");
    await h.advance(10_000);
    expect(h.phase()).toBe("idle");
  });

  it("should end when another command follows on the channel", async () => {
    const h = await mount();
    h.press();
    await h.command(1);
    await h.advance(1000);
    expect(h.phase()).toBe("waiting");
    await h.command(0);
    expect(h.phase()).toBe("idle");
  });

  it("should not take the end of its own pulse as another command", async () => {
    const h = await mount({ mode: "pulse" });
    h.press();
    await h.command(1);
    await h.command(0);
    await h.advance(1000);
    expect(h.phase()).toBe("waiting");
  });

  it("should end when another takes control", async () => {
    const h = await mount();
    h.press();
    await h.advance(1000);
    await h.update({ lost: true });
    expect(h.phase()).toBe("idle");
  });
});
