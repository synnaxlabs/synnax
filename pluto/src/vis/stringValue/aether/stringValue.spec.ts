// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, scale, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { theming } from "@/theming/aether";
import { diagram } from "@/vis/diagram/aether";
import type { draw2d } from "@/vis/draw2d";
import { canvasTest } from "@/vis/render/testutil";
import { stringValue } from "@/vis/stringValue/aether";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);

const BOX = box.construct({ x: 10, y: 20 }, { width: 200, height: 30 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

const { GLYPH_WIDTH } = canvasTest;

// The look of a value that sets none.
const LOOK = { size: 14, weight: 400 };

type State = z.infer<typeof stringValue.stateZ>;

interface SetupOptions {
  value?: string;
  state?: Partial<z.input<typeof stringValue.stateZ>>;
}

// Mounts a StringValue in a Diagram under the real provider stack with a recording
// render context, and draws the first frame. No render loop runs in tests: `draw` runs
// one Diagram frame, the way the loop would.
const setup = ({ value = "", state = {} }: SetupOptions = {}) => {
  const source = telemTest.source<string>(value);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry: stringValue.REGISTRY,
    children: {
      s: {
        type: stringValue.StringValue.TYPE,
        state: stringValue.stateZ.parse({
          box: BOX,
          telem: telemTest.stringSourceSpec(source),
          ...state,
        }),
      },
    },
  });
  const component = h.child<stringValue.StringValue>("s");
  const draw = (): void => {
    h.component.render();
  };
  const setState = (next: (prev: State) => State): void =>
    h.setChildState("s", stringValue.StringValue.TYPE, next(component.state));
  draw();
  return { h, component, source, recorder, draw, setState };
};

const LAYOUT_CTX: Parameters<stringValue.StringValue["layout"]>[0] = {
  region: REGION,
  canvases: ["upper2d"],
  pointer: null,
  viewportScale: scale.XY.IDENTITY,
};

const calls = (recorder: canvasTest.Recorder, op: string) =>
  recorder.upper2d.calls.filter((c) => c.op === op);

const fillTexts = (recorder: canvasTest.Recorder): string[] =>
  calls(recorder, "fillText").map((c) => c.args[0] as string);

const fades = (recorder: canvasTest.Recorder): draw2d.FillTextOptions["fade"][] =>
  calls(recorder, "fillText").map((c) => (c.args[3] as draw2d.FillTextOptions).fade);

const lastFillStyle = (recorder: canvasTest.Recorder): string | undefined =>
  calls(recorder, "set:fillStyle").at(-1)?.args[0] as string | undefined;

describe("stringValue.StringValue", () => {
  describe("asked", () => {
    const checkOf = (component: stringValue.StringValue): box.Box | null | undefined =>
      component.layout(LAYOUT_CTX)?.check;

    it("should draw a check after a text that is what was asked", () => {
      const { component, recorder } = setup({ value: "ARM", state: { asked: "ARM" } });
      const check = checkOf(component);
      if (check == null) throw new Error("expected a check");
      expect(box.left(check)).toBe(box.left(BOX) + 3 * GLYPH_WIDTH + 5);
      expect(calls(recorder, "stroke")).toHaveLength(1);
    });

    it("should draw no check for another text, no request, or a stale text", () => {
      const s = setup({ value: "ARM", state: { asked: "SAFE" } });
      expect(checkOf(s.component)).toBeNull();
      s.setState((prev) => ({ ...prev, asked: undefined }));
      expect(checkOf(s.component)).toBeNull();
      s.setState((prev) => ({ ...prev, asked: "ARM", stale: true }));
      expect(checkOf(s.component)).toBeNull();
    });

    it("should give a check room inside its box after a long text", () => {
      const long = "A".repeat(60);
      const { component } = setup({ value: long, state: { asked: long } });
      const check = checkOf(component);
      if (check == null) throw new Error("expected a check");
      expect(box.right(check)).toBeCloseTo(box.right(BOX));
    });
  });

  describe("sent", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    const send = (s: ReturnType<typeof setup>, value: string): void =>
      s.setState((prev) => ({ ...prev, sent: { value, sends: 1, waits: true } }));
    const NOTHING = { value: null, sends: 0, waits: false };

    it("should report the wait for its text until the text arrives", () => {
      const s = setup({ value: "SAFE", state: { sent: NOTHING } });
      send(s, "ARM");
      vi.advanceTimersByTime(199);
      expect(s.component.state.wait).toBe("idle");
      vi.advanceTimersByTime(1);
      expect(s.component.state.wait).toBe("waiting");
      s.source.setValue("ARM");
      expect(s.component.state.wait).toBe("idle");
    });

    it("should report a text that did not change after 5 seconds", () => {
      const s = setup({ value: "SAFE", state: { sent: NOTHING } });
      send(s, "ARM");
      vi.advanceTimersByTime(5000);
      expect(s.component.state.wait).toBe("unapplied");
      s.source.setValue("ARM");
      expect(s.component.state.wait).toBe("idle");
    });

    it("should not take a first text as a move of the device", () => {
      const s = setup({ state: { sent: NOTHING } });
      send(s, "ARM");
      s.source.setValue("SAFE");
      vi.advanceTimersByTime(5000);
      expect(s.component.state.wait).toBe("unapplied");
    });

    it("should leave no timer after it is deleted", () => {
      const s = setup({ value: "SAFE", state: { sent: NOTHING } });
      send(s, "ARM");
      expect(vi.getTimerCount()).toBeGreaterThan(0);
      s.h.deleteChild("s");
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should report no wait with no sent text", () => {
      const s = setup({ value: "SAFE" });
      vi.advanceTimersByTime(10_000);
      expect(s.component.state.wait).toBe("idle");
    });
  });

  describe("schema", () => {
    // The worker draws the text, so the value never crosses to the DOM.
    it("should keep the value off the state", () => {
      expect(stringValue.stateZ.parse({ box: BOX })).not.toHaveProperty("value");
    });
  });

  describe("drawing", () => {
    it("should draw the source's value when it mounts", () => {
      const { recorder } = setup({ value: "IDLE" });
      expect(fillTexts(recorder)).toEqual(["IDLE"]);
    });

    it("should redraw when the source sends a new value", () => {
      const { source, recorder } = setup({ value: "IDLE" });
      recorder.clear();
      source.setValue("ARMED");
      recorder.renderLast(diagram.Diagram.TYPE);
      expect(fillTexts(recorder)).toEqual(["ARMED"]);
    });

    // The middle baseline centers the em box, which sits below the capitals.
    it("should start the text at the box's left edge and center its capitals", () => {
      const { recorder } = setup({ value: "IDLE" });
      const font = theme.fontString(THEME, { ...LOOK, variant: "numeric" });
      const [call] = calls(recorder, "fillText");
      expect(call.args.slice(1, 3)).toEqual([
        box.left(BOX),
        box.center(BOX).y + recorder.text.capHeight(font) / 2,
      ]);
      expect(calls(recorder, "set:textAlign").at(-1)?.args[0]).toBe("left");
      expect(calls(recorder, "set:textBaseline").at(-1)?.args[0]).toBe("alphabetic");
    });

    it("should center text that fits when its justify is center", () => {
      const { recorder } = setup({ value: "IDLE", state: { justify: "center" } });
      const [call] = calls(recorder, "fillText");
      expect(call.args[1]).toBe(box.center(BOX).x - 2 * GLYPH_WIDTH);
    });

    it("should end text that fits at the right edge when its justify is right", () => {
      const { recorder } = setup({ value: "IDLE", state: { justify: "right" } });
      const [call] = calls(recorder, "fillText");
      expect(call.args[1]).toBe(box.right(BOX) - 4 * GLYPH_WIDTH);
    });

    // The glyph atlas holds a fixed set of characters and drops the rest.
    it("should draw any character with the canvas's own text rendering", () => {
      const { recorder } = setup({ value: "état 👍" });
      const [call] = calls(recorder, "fillText");
      expect(call.args[0]).toBe("état 👍");
      expect(call.args[3]).toEqual({ useAtlas: false });
    });

    it("should draw with tabular digits in the configured look", () => {
      const look = { size: 27, weight: 600 };
      const { recorder } = setup({ value: "IDLE", state: { look } });
      expect(calls(recorder, "set:font").at(-1)?.args[0]).toBe(
        theme.fontString(THEME, { ...look, variant: "numeric" }),
      );
    });

    it("should draw through the diagram's viewport scale", () => {
      const { h, recorder, draw } = setup({ value: "IDLE" });
      h.setState((p) => ({ ...p, zoom: 2 }));
      recorder.clear();
      draw();
      expect(recorder.upper2d.raw.calls).toContainEqual({
        op: "setTransform",
        args: [2, 0, 0, 2, 0, 0],
      });
    });

    it("should draw nothing when the box is empty", () => {
      const { recorder } = setup({ value: "IDLE", state: { box: box.ZERO } });
      expect(fillTexts(recorder)).toEqual([]);
    });

    it("should draw nothing for an empty value", () => {
      const { recorder } = setup({ value: "" });
      expect(fillTexts(recorder)).toEqual([]);
    });

    it("should draw nothing on the lower canvas", () => {
      const { recorder, draw } = setup({ value: "IDLE" });
      recorder.clear();
      draw();
      expect(recorder.lower2d.calls).toHaveLength(0);
    });
  });

  describe("overflow", () => {
    const narrow = box.construct(xy.ZERO, { width: 6 * GLYPH_WIDTH, height: 30 });
    // Lyra fades overflowing text over its last 2.25rem.
    const FADE = { end: 6 * GLYPH_WIDTH, width: 2.25 * THEME.sizes.base };

    it("should draw a value that fits with no fade", () => {
      const { recorder } = setup({ value: "ABCDEF", state: { box: narrow } });
      expect(fillTexts(recorder)).toEqual(["ABCDEF"]);
      expect(fades(recorder)).toEqual([undefined]);
    });

    it("should fade out the end of a value too long for the box", () => {
      const { recorder } = setup({ value: "ABCDEFGHIJ", state: { box: narrow } });
      expect(fillTexts(recorder)).toEqual(["ABCDEFGHIJ"]);
      expect(fades(recorder)).toEqual([FADE]);
    });

    it.each(["center", "right"] as const)(
      "should start a value too long for the box at the left edge with justify %s",
      (justify) => {
        const { recorder } = setup({
          value: "ABCDEFGHIJ",
          state: { box: narrow, justify },
        });
        const [call] = calls(recorder, "fillText");
        expect(call.args[1]).toBe(box.left(narrow));
        expect(fades(recorder)).toEqual([FADE]);
      },
    );

    // Emoji ignore the fade, so only the clip keeps them inside the box.
    it("should clip a value too long for the box to the box", () => {
      const { recorder } = setup({ value: "ABCDEFGHIJ", state: { box: narrow } });
      expect(calls(recorder, "scissor").map((c) => c.args[0])).toEqual([narrow]);
    });

    it("should claim the box it clips to when the value overflows", () => {
      const { component } = setup({ value: "ABCDEFGHIJ", state: { box: narrow } });
      expect(component.layout(LAYOUT_CTX)?.box).toEqual(narrow);
    });

    it("should not clip a value that fits", () => {
      const { recorder } = setup({ value: "ABCDEF", state: { box: narrow } });
      expect(calls(recorder, "scissor")).toEqual([]);
    });

    // A web font that loads after the first draw changes the text's width, but not the
    // value, the font string, or the box. The load sets a new theme value, as the
    // update here does.
    it("should measure the value again when a font loads", () => {
      const { h, recorder, draw } = setup({
        value: "ABCDEF",
        state: { box: narrow },
      });
      vi.spyOn(recorder.text, "dimensions").mockImplementation((label) => ({
        width: label.length * 12,
        height: 12,
      }));
      const provider = h.providers.theming!;
      provider._updateState({
        path: [provider.key],
        type: theming.Provider.TYPE,
        state: { theme: { ...THEME, key: "loaded" }, fontURLs: [] },
        create: () => {
          throw new Error("should not create");
        },
      });
      recorder.clear();
      draw();
      expect(fades(recorder)).toEqual([FADE]);
    });

    it("should stop fading the value in a box that grows to fit it", () => {
      const { recorder, draw, setState } = setup({
        value: "ABCDEFGHIJ",
        state: { box: narrow },
      });
      recorder.clear();
      setState((p) => ({ ...p, box: BOX }));
      draw();
      expect(fades(recorder)).toEqual([undefined]);
    });
  });

  describe("color", () => {
    it("should use the theme's text color when no color is set", () => {
      const { recorder } = setup({ value: "IDLE" });
      expect(lastFillStyle(recorder)).toBe(color.hex(THEME.colors.text));
    });

    it("should use the configured color", () => {
      const configured = color.construct("#00ff00");
      const { recorder } = setup({
        value: "IDLE",
        state: { look: { ...LOOK, color: configured } },
      });
      expect(lastFillStyle(recorder)).toBe(color.hex(configured));
    });
  });

  describe("placeholder", () => {
    it("should draw the placeholder in the rest gray while the value is empty", () => {
      const configured = color.construct("#00ff00");
      const { recorder } = setup({
        value: "",
        state: { placeholder: "--", look: { ...LOOK, color: configured } },
      });
      expect(fillTexts(recorder)).toEqual(["--"]);
      expect(lastFillStyle(recorder)).toBe(color.hex(THEME.colors.gray.l9));
    });

    it("should draw the placeholder in the quiet color of a dark fill", () => {
      const fill = color.construct("#1a1a1a");
      const { recorder } = setup({ value: "", state: { placeholder: "--", fill } });
      expect(lastFillStyle(recorder)).toBe(color.hex(theme.mutedTextOn(THEME, fill)));
    });

    it("should draw the value in its own color once the source sends one", () => {
      const { source, recorder } = setup({ value: "", state: { placeholder: "--" } });
      recorder.clear();
      source.setValue("ARMED");
      recorder.renderLast(diagram.Diagram.TYPE);
      expect(fillTexts(recorder)).toEqual(["ARMED"]);
      expect(lastFillStyle(recorder)).toBe(color.hex(THEME.colors.text));
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("should keep the text color once the source goes quiet", () => {
      const { component, source, recorder, draw } = setup({
        state: { stalenessTimeout: TimeSpan.seconds(1).nanoseconds },
      });
      source.setValue("ARMED");
      vi.advanceTimersByTime(1250);
      expect(component.state.stale).toBe(true);
      recorder.clear();
      draw();
      expect(lastFillStyle(recorder)).toBe(color.hex(THEME.colors.text));
    });
  });

  describe("source", () => {
    it("should follow the new source when the telem spec changes", () => {
      const { source, recorder, draw, setState } = setup({ value: "FIRST" });
      const next = telemTest.source("SECOND");
      recorder.clear();
      setState((p) => ({ ...p, telem: telemTest.stringSourceSpec(next) }));
      draw();
      expect(fillTexts(recorder)).toEqual(["SECOND"]);
      recorder.clear();
      source.setValue("IGNORED");
      expect(recorder.loopCalls).toEqual([]);
      next.cleanup();
    });
  });
});
