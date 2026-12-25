// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { TelemTest } from "@/telem/testutil";
import { renderAether } from "@/testutil/internal";
import { Button } from "@/vis/button";
import { button } from "@/vis/button/aether";

// Mounts the Aether Button under the real provider stack with a registered test sink.
// Handlers are called directly on the typed `h.component`, and the writes they make are
// asserted against the test sink.
const setup = (mode?: button.Mode) => {
  const sink = telemTest.sink<boolean>();
  const h = renderAether(button.Button, {
    state: button.buttonStateZ.parse({
      sink: telemTest.booleanSinkSpec(sink),
      ...(mode != null ? { mode } : {}),
    }),
  });
  return { h, sink };
};

describe("button/aether/Button", () => {
  describe("schema", () => {
    it("should default to fire mode", () => {
      expect(button.buttonStateZ.parse({}).mode).toBe("fire");
    });

    it("should accept a mode override", () => {
      expect(button.buttonStateZ.parse({ mode: "pulse" }).mode).toBe("pulse");
    });
  });

  describe("fire mode", () => {
    it("should write true on mouse up", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseUp();
      expect(sink.values).toEqual([true]);
    });

    it("should do nothing on mouse down", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      expect(sink.values).toEqual([]);
    });

    it("should write a single true across a full press", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([true]);
    });
  });

  describe("momentary mode", () => {
    it("should write true on mouse down", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      expect(sink.values).toEqual([true]);
    });

    it("should write false on mouse up", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseUp();
      expect(sink.values).toEqual([false]);
    });

    it("should write true then false across a full press", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([true, false]);
    });
  });

  describe("when a momentary press ends with no mouse up", () => {
    it("should write false when the button is deleted", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.unmount();
      expect(sink.values).toEqual([true, false]);
    });

    it("should write false before it cleans up the sink", () => {
      const { h, sink } = setup("momentary");
      const calls: string[] = [];
      vi.spyOn(sink, "set").mockImplementation((v) => calls.push(`set ${v}`));
      vi.spyOn(sink, "cleanup").mockImplementation(() => calls.push("cleanup"));
      h.component.onMouseDown();
      h.unmount();
      expect(calls).toEqual(["set true", "set false", "cleanup"]);
    });

    it("should write nothing more when the press ended before the delete", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.component.onMouseUp();
      h.unmount();
      expect(sink.values).toEqual([true, false]);
    });

    it.each(["fire", "pulse"] as const)(
      "should write nothing on the delete of a pressed %s button",
      (mode) => {
        const { h, sink } = setup(mode);
        h.component.onMouseDown();
        const before = [...sink.values];
        h.unmount();
        expect(sink.values).toEqual(before);
      },
    );
  });

  describe("when a button changes during a momentary press", () => {
    it.each(["fire", "pulse"] as const)(
      "should write false on mouse up after a change to %s",
      (mode) => {
        const { h, sink } = setup("momentary");
        h.component.onMouseDown();
        h.setState((p) => ({ ...p, mode }));
        h.component.onMouseUp();
        expect(sink.values).toEqual([true, false]);
      },
    );

    it("should write false to the sink that the press wrote true to", () => {
      const { h, sink } = setup("momentary");
      const next = telemTest.sink<boolean>();
      h.component.onMouseDown();
      h.setState((p) => ({ ...p, sink: telemTest.booleanSinkSpec(next) }));
      h.component.onMouseUp();
      expect(sink.values).toEqual([true, false]);
      expect(next.values).toEqual([]);
    });
  });

  describe("pulse mode", () => {
    it("should write true then false on mouse down", () => {
      const { h, sink } = setup("pulse");
      h.component.onMouseDown();
      expect(sink.values).toEqual([true, false]);
    });

    it("should do nothing on mouse up", () => {
      const { h, sink } = setup("pulse");
      h.component.onMouseUp();
      expect(sink.values).toEqual([]);
    });
  });

  describe("mode changes", () => {
    it("should apply a new mode after a state update", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      expect(sink.values).toEqual([]);
      h.setState((p) => ({ ...p, mode: "momentary" }));
      h.component.onMouseDown();
      expect(sink.values).toEqual([true]);
    });
  });

  describe("afterDelete", () => {
    it("should clean up the sink", () => {
      const { h, sink } = setup("fire");
      const cleanupSpy = vi.spyOn(sink, "cleanup");
      h.unmount();
      expect(cleanupSpy).toHaveBeenCalled();
    });
  });

  // The Aether Button carries the behavior above; Button.use is a thin React
  // adapter over its RPC methods. These tests cover only that adapter wiring.
  describe("Button.use (React adapter)", () => {
    const TestWrapper = TelemTest.createTestWrapper({ registry: button.REGISTRY });

    it("should expose handlers with onClick aliasing mouse up", () => {
      const { result } = renderHook(
        () =>
          Button.use({
            aetherKey: "btn",
            sink: telem.noopBooleanSinkSpec,
            mode: "fire",
          }),
        { wrapper: TestWrapper },
      );
      expect(result.current.onMouseDown).toBeDefined();
      expect(result.current.onMouseUp).toBeDefined();
      expect(result.current.onClick).toBe(result.current.onMouseUp);
    });
  });
});
