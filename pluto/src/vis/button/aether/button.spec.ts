// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { button } from "@/vis/button/aether";

// Mounts the Aether Button under the real provider stack with a registered test sink.
// Handlers are called directly on the typed `h.component`, and the writes they make are
// asserted against the test sink.
const setup = (mode?: button.Mode) => {
  const sink = telemTest.sink<number>();
  const h = renderAether(button.Button, {
    state: button.buttonStateZ.parse({
      sink: telemTest.numberSinkSpec(sink),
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
    it("should write 1 on mouse up", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseUp();
      expect(sink.values).toEqual([1]);
    });

    it("should do nothing on mouse down", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      expect(sink.values).toEqual([]);
    });

    it("should write a single 1 across a full press", () => {
      const { h, sink } = setup("fire");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([1]);
    });
  });

  describe("momentary mode", () => {
    it("should write 1 on mouse down", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      expect(sink.values).toEqual([1]);
    });

    it("should write 0 on mouse up", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseUp();
      expect(sink.values).toEqual([0]);
    });

    it("should write 1 then 0 across a full press", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.component.onMouseUp();
      expect(sink.values).toEqual([1, 0]);
    });

    it("should mark only the release as the end of a hold", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      expect(sink.ends).toEqual([]);
      h.component.onMouseUp();
      expect(sink.ends).toEqual([0]);
    });
  });

  describe("when a momentary press ends with no mouse up", () => {
    it("should write 0 when the button is deleted", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.unmount();
      expect(sink.values).toEqual([1, 0]);
    });

    it("should write 0 before it cleans up the sink", () => {
      const { h, sink } = setup("momentary");
      const calls: string[] = [];
      vi.spyOn(sink, "set").mockImplementation((v) => calls.push(`set ${v}`));
      vi.spyOn(sink, "cleanup").mockImplementation(() => calls.push("cleanup"));
      h.component.onMouseDown();
      h.unmount();
      expect(calls).toEqual(["set 1", "set 0", "cleanup"]);
    });

    it("should write nothing more when the press ended before the delete", () => {
      const { h, sink } = setup("momentary");
      h.component.onMouseDown();
      h.component.onMouseUp();
      h.unmount();
      expect(sink.values).toEqual([1, 0]);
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
      "should write 0 on mouse up after a change to %s",
      (mode) => {
        const { h, sink } = setup("momentary");
        h.component.onMouseDown();
        h.setState((p) => ({ ...p, mode }));
        h.component.onMouseUp();
        expect(sink.values).toEqual([1, 0]);
      },
    );

    it("should write 0 to the sink that the press wrote 1 to", () => {
      const { h, sink } = setup("momentary");
      const next = telemTest.sink<number>();
      h.component.onMouseDown();
      h.setState((p) => ({ ...p, sink: telemTest.numberSinkSpec(next) }));
      h.component.onMouseUp();
      expect(sink.values).toEqual([1, 0]);
      expect(next.values).toEqual([]);
    });
  });

  describe("pulse mode", () => {
    it("should write 1 then 0 on mouse down", () => {
      const { h, sink } = setup("pulse");
      h.component.onMouseDown();
      expect(sink.values).toEqual([1, 0]);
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
      expect(sink.values).toEqual([1]);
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
});
