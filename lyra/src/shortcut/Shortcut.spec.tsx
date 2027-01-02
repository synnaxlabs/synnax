// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { runtime } from "@synnaxlabs/x";
import { act, fireEvent, render, renderHook } from "@testing-library/react";
import {
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useEffect,
  useRef,
} from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  onTestFinished,
  vi,
} from "vitest";

import { Shortcut } from "@/shortcut";
import { createRenderCounter } from "@/testutil";

interface ProvidesProps extends PropsWithChildren {
  command: string;
  handler: () => void;
}

const Provides = ({ command, handler, children }: ProvidesProps): ReactNode => {
  Shortcut.useCommand(command, handler);
  return children;
};

const press = (init: KeyboardEventInit, target: Element = document.body): boolean =>
  fireEvent.keyDown(target, init);

const bind = (bindings: Record<string, string[]>, os: runtime.OS = "Windows"): Mock => {
  const handler = vi.fn();
  render(
    <Shortcut.Provider bindings={bindings} os={os}>
      {Object.keys(bindings).map((command) => (
        <Provides key={command} command={command} handler={() => handler(command)} />
      ))}
    </Shortcut.Provider>,
  );
  return handler;
};

describe("Shortcut", () => {
  describe("parse", () => {
    it("should parse the modifiers and the key of a chord", () => {
      expect(Shortcut.parse("Mod+Shift+p")).toEqual([
        { key: "P", mod: true, control: false, alt: false, shift: true },
      ]);
    });

    it("should parse Click as the key of a mouse gesture", () => {
      expect(Shortcut.parse("Shift+Click")).toEqual([
        { key: "Click", mod: false, control: false, alt: false, shift: true },
      ]);
    });

    it.each(["Drag", "Scroll", "RightClick", "RightDrag", "MiddleClick", "MiddleDrag"])(
      "should parse %s as the key of a mouse gesture",
      (gesture) => {
        expect(Shortcut.parse(`Alt+${gesture}`)).toEqual([
          { key: gesture, mod: false, control: false, alt: true, shift: false },
        ]);
      },
    );

    it("should parse a lone modifier as a chord with no key", () => {
      expect(Shortcut.parse("Shift")).toEqual([
        { key: "", mod: false, control: false, alt: false, shift: true },
      ]);
      expect(Shortcut.parse("Mod")).toEqual([
        { key: "", mod: true, control: false, alt: false, shift: false },
      ]);
    });

    it("should parse a sequence of chords", () => {
      expect(Shortcut.parse("G G").map((c) => c.key)).toEqual(["G", "G"]);
    });

    it.each([
      "Shift",
      "Alt",
      "Mod",
      "Control",
      "Click",
      "Drag",
      "Scroll",
      "RightClick",
      "RightDrag",
      "MiddleClick",
      "MiddleDrag",
      "Mod+Shift+MiddleDrag",
    ])("should format %s back to the same text", (binding) => {
      expect(Shortcut.format(Shortcut.parse(binding))).toBe(binding);
    });

    it("should format modifiers in a fixed order", () => {
      expect(Shortcut.format(Shortcut.parse("Shift+Alt+Control+Mod+F3"))).toBe(
        "Mod+Control+Alt+Shift+F3",
      );
    });

    it.each([
      ["Ctrl+P", 'Shortcut "Ctrl+P" has an unknown modifier "Ctrl"'],
      ["Mod+Mod+P", 'Shortcut "Mod+Mod+P" repeats "Mod"'],
      ["Mod+Return", 'Shortcut "Mod+Return" has an unknown key "Return"'],
      ["Mod+", 'Shortcut "Mod+" has an unknown key ""'],
      ["Shift+Alt", 'Shortcut "Shift+Alt" has an unknown key "Alt"'],
      ["Right click", 'Shortcut "Right click" has an unknown key "Right"'],
    ])("should reject %s", (binding, message) => {
      expect(() => Shortcut.parse(binding)).toThrow(message);
    });
  });

  describe("matching", () => {
    it("should run the command bound to a chord", () => {
      const handler = bind({ "palette.open": ["Mod+P"] });
      press({ key: "p", code: "KeyP", ctrlKey: true });
      expect(handler).toHaveBeenCalledExactlyOnceWith("palette.open");
    });

    it("should prevent the default of a press that runs a command", () => {
      bind({ "palette.open": ["Mod+P"] });
      expect(press({ key: "p", code: "KeyP", ctrlKey: true })).toBe(false);
      expect(press({ key: "o", code: "KeyO", ctrlKey: true })).toBe(true);
    });

    it("should keep a press that runs a command from the window", () => {
      bind({ "palette.open": ["Mod+P"] });
      const reached = vi.fn();
      window.addEventListener("keydown", reached);
      onTestFinished(() => window.removeEventListener("keydown", reached));
      press({ key: "p", code: "KeyP", ctrlKey: true });
      expect(reached).not.toHaveBeenCalled();
      press({ key: "o", code: "KeyO", ctrlKey: true });
      expect(reached).toHaveBeenCalledOnce();
    });

    it("should run no gesture or lone modifier on a key press", () => {
      const handler = bind({
        shift: ["Shift"],
        mod: ["Mod"],
        drag: ["Shift+Drag"],
        scroll: ["Scroll"],
      });
      press({ key: "Shift", code: "ShiftLeft", shiftKey: true });
      press({ key: "Control", code: "ControlLeft", ctrlKey: true });
      press({ key: "Unidentified", code: "", shiftKey: true });
      press({ key: "S", code: "KeyS", shiftKey: true });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should require the modifiers to match exactly", () => {
      const handler = bind({ "palette.open": ["Mod+P"] });
      press({ key: "P", code: "KeyP", ctrlKey: true, shiftKey: true });
      press({ key: "p", code: "KeyP" });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should read Mod as Command and Control as itself on macOS", () => {
      const handler = bind(
        { "palette.open": ["Mod+P"], "line.start": ["Control+A"] },
        "macOS",
      );
      press({ key: "p", code: "KeyP", ctrlKey: true });
      expect(handler).not.toHaveBeenCalled();
      press({ key: "p", code: "KeyP", metaKey: true });
      press({ key: "a", code: "KeyA", ctrlKey: true });
      expect(handler.mock.calls).toEqual([["palette.open"], ["line.start"]]);
    });

    it("should read Control as Ctrl off macOS", () => {
      const handler = bind({ "path.edit": ["Control+L"] }, "Windows");
      press({ key: "l", code: "KeyL", ctrlKey: true });
      expect(handler.mock.calls).toEqual([["path.edit"]]);
    });

    it("should read Mod as Ctrl when the OS is unknown", () => {
      const userAgent = vi
        .spyOn(window.navigator, "userAgent", "get")
        .mockReturnValue("Mozilla/5.0 (X11; CrOS x86_64 14541.0.0)");
      onTestFinished(() => userAgent.mockRestore());
      const handler = vi.fn();
      render(
        <Shortcut.Provider bindings={{ "palette.open": ["Mod+P"] }}>
          <Provides command="palette.open" handler={handler} />
        </Shortcut.Provider>,
      );
      press({ key: "p", code: "KeyP", ctrlKey: true });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should ignore the Windows key outside macOS", () => {
      const handler = bind({ "palette.open": ["Mod+P"] });
      press({ key: "p", code: "KeyP", ctrlKey: true, metaKey: true });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should follow the layout's letter, not its position", () => {
      const handler = bind({ undo: ["Mod+Z"] });
      // AZERTY puts W where QWERTY has Z.
      press({ key: "w", code: "KeyZ", ctrlKey: true });
      expect(handler).not.toHaveBeenCalled();
      press({ key: "z", code: "KeyW", ctrlKey: true });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should use the position when the character is not ASCII", () => {
      const handler = bind({ undo: ["Mod+Z"], select: ["Alt+A"] }, "macOS");
      press({ key: "я", code: "KeyZ", metaKey: true });
      press({ key: "å", code: "KeyA", altKey: true });
      expect(handler.mock.calls).toEqual([["undo"], ["select"]]);
    });

    it("should use the position on the digit row", () => {
      const handler = bind({ "tab.first": ["Mod+1"] });
      // AZERTY types & on the 1 key.
      press({ key: "&", code: "Digit1", ctrlKey: true });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should match a symbol that Shift typed with or without Shift", () => {
      const handler = bind({ help: ["?"], sheet: ["Mod+Shift+/"] });
      press({ key: "?", code: "Slash", shiftKey: true });
      press({ key: "?", code: "Slash", ctrlKey: true, shiftKey: true });
      expect(handler.mock.calls).toEqual([["help"], ["sheet"]]);
    });

    it("should match the + key as Plus on any layout", () => {
      const handler = bind({ "zoom.in": ["Mod+Plus"], "bracket.right": ["Mod+]"] });
      // German puts + on its own key, where US has ].
      press({ key: "+", code: "BracketRight", ctrlKey: true });
      // US types + with Shift on the = key.
      press({ key: "+", code: "Equal", ctrlKey: true, shiftKey: true });
      press({ key: "+", code: "NumpadAdd", ctrlKey: true });
      expect(handler.mock.calls).toEqual([["zoom.in"], ["zoom.in"], ["zoom.in"]]);
    });

    it("should not drop a Shift that typed nothing", () => {
      const handler = bind({ sheet: ["Mod+/"] }, "macOS");
      // macOS sends the unshifted character while Command is held.
      press({ key: "/", code: "Slash", metaKey: true, shiftKey: true });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should skip key repeat and input method composition", () => {
      const handler = bind({ "palette.open": ["Mod+P"] });
      press({ key: "p", code: "KeyP", ctrlKey: true, repeat: true });
      press({ key: "p", code: "KeyP", ctrlKey: true, isComposing: true });
      // Safari marks the first key of a composition only with the keyCode.
      // eslint-disable-next-line @typescript-eslint/no-deprecated
      press({ key: "p", code: "KeyP", ctrlKey: true, keyCode: 229 });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should block the default of a held chord it bound, and run it once", () => {
      const handler = bind({ "palette.open": ["Mod+P"] });
      expect(press({ key: "p", code: "KeyP", ctrlKey: true })).toBe(false);
      expect(press({ key: "p", code: "KeyP", ctrlKey: true, repeat: true })).toBe(
        false,
      );
      expect(handler).toHaveBeenCalledTimes(1);
      expect(press({ key: "o", code: "KeyO", ctrlKey: true, repeat: true })).toBe(true);
    });

    describe("repeat", () => {
      const HOLD: KeyboardEventInit = { key: "=", code: "Equal", ctrlKey: true };

      const renderZoom = (repeat?: boolean) => {
        const handler = vi.fn();
        const Zoom = ({ shown }: { shown: boolean }): ReactElement => (
          <Shortcut.Provider bindings={{ zoom: ["Mod+="] }} os="Windows">
            {shown && (
              <Shortcut.Handler command="zoom" onRun={handler} repeat={repeat} />
            )}
          </Shortcut.Provider>
        );
        const { rerender } = render(<Zoom shown />);
        return { handler, hide: () => rerender(<Zoom shown={false} />) };
      };

      it("should run a handler that opts in again on each repeat of its key", () => {
        const { handler } = renderZoom(true);
        expect(press(HOLD)).toBe(false);
        expect(press({ ...HOLD, repeat: true })).toBe(false);
        expect(press({ ...HOLD, repeat: true })).toBe(false);
        expect(handler).toHaveBeenCalledTimes(3);
      });

      it("should run a handler once on a held key by default", () => {
        const { handler } = renderZoom();
        press(HOLD);
        expect(press({ ...HOLD, repeat: true })).toBe(false);
        expect(handler).toHaveBeenCalledOnce();
      });

      it("should run nothing on a repeat once the handler is gone", () => {
        const { handler, hide } = renderZoom(true);
        press(HOLD);
        hide();
        press({ ...HOLD, repeat: true });
        expect(handler).toHaveBeenCalledOnce();
      });

      it("should run nothing on a repeat of a chord that starts a sequence", () => {
        const handler = vi.fn();
        render(
          <Shortcut.Provider bindings={{ save: ["Mod+K Mod+S"] }} os="Windows">
            <Shortcut.Handler command="save" onRun={handler} repeat />
          </Shortcut.Provider>,
        );
        press({ key: "k", code: "KeyK", ctrlKey: true });
        expect(press({ key: "k", code: "KeyK", ctrlKey: true, repeat: true })).toBe(
          false,
        );
        expect(handler).not.toHaveBeenCalled();
      });
    });

    it("should skip a character typed with AltGr", () => {
      const handler = bind({ select: ["Mod+Alt+Q"] });
      press({
        key: "@",
        code: "KeyQ",
        ctrlKey: true,
        altKey: true,
        modifierAltGraph: true,
      });
      expect(handler).not.toHaveBeenCalled();
    });
  });

  describe("preventDefaultOn", () => {
    const block = (os: runtime.OS = "Windows"): void => {
      render(<Shortcut.Provider preventDefaultOn={["Mod+G", "Mod+Shift+G"]} os={os} />);
    };

    it("should prevent the default of a listed chord that runs no command", () => {
      block();
      expect(press({ key: "g", code: "KeyG", ctrlKey: true })).toBe(false);
      expect(press({ key: "G", code: "KeyG", ctrlKey: true, shiftKey: true })).toBe(
        false,
      );
    });

    it("should prevent the default of a held listed chord", () => {
      block();
      press({ key: "g", code: "KeyG", ctrlKey: true });
      expect(press({ key: "g", code: "KeyG", ctrlKey: true, repeat: true })).toBe(
        false,
      );
    });

    it("should leave the default of a chord it does not list", () => {
      block();
      expect(press({ key: "j", code: "KeyJ", ctrlKey: true })).toBe(true);
      expect(press({ key: "g", code: "KeyG" })).toBe(true);
    });

    it("should let a listed chord reach the window", () => {
      block();
      const reached = vi.fn();
      window.addEventListener("keydown", reached);
      onTestFinished(() => window.removeEventListener("keydown", reached));
      press({ key: "g", code: "KeyG", ctrlKey: true });
      expect(reached).toHaveBeenCalledOnce();
    });

    it("should read Mod as Command on macOS", () => {
      block("macOS");
      expect(press({ key: "g", code: "KeyG", metaKey: true })).toBe(false);
      expect(press({ key: "g", code: "KeyG", ctrlKey: true })).toBe(true);
    });

    it("should block a listed chord typed in a text field", () => {
      block();
      const input = document.createElement("input");
      document.body.appendChild(input);
      onTestFinished(() => input.remove());
      expect(press({ key: "g", code: "KeyG", ctrlKey: true }, input)).toBe(false);
    });
  });

  describe("text fields", () => {
    let input: HTMLInputElement;
    beforeEach(() => {
      input = document.body.appendChild(document.createElement("input"));
    });
    afterEach(() => input.remove());

    it("should keep single keys and Shift chords in the field", () => {
      const handler = bind({ "toolbar.channels": ["C"], next: ["Shift+N"] });
      press({ key: "c", code: "KeyC" }, input);
      press({ key: "N", code: "KeyN", shiftKey: true }, input);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should keep Alt chords and macOS Control chords in the field", () => {
      const handler = bind({ select: ["Alt+A"], "line.start": ["Control+A"] }, "macOS");
      press({ key: "å", code: "KeyA", altKey: true }, input);
      press({ key: "a", code: "KeyA", ctrlKey: true }, input);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should keep the field's own Mod chords in the field", () => {
      const handler = bind({
        copy: ["Mod+C"],
        redo: ["Mod+Shift+Z", "Mod+Y"],
        "word.select": ["Mod+Shift+ArrowLeft"],
        "word.delete": ["Mod+Backspace"],
      });
      press({ key: "c", code: "KeyC", ctrlKey: true }, input);
      press({ key: "Z", code: "KeyZ", ctrlKey: true, shiftKey: true }, input);
      press({ key: "y", code: "KeyY", ctrlKey: true }, input);
      press(
        { key: "ArrowLeft", code: "ArrowLeft", ctrlKey: true, shiftKey: true },
        input,
      );
      press({ key: "Backspace", code: "Backspace", ctrlKey: true }, input);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should keep Alt with an arrow or Space in the field", () => {
      const handler = bind({ back: ["Alt+ArrowLeft"], space: ["Alt+Space"] }, "macOS");
      press({ key: "ArrowLeft", code: "ArrowLeft", altKey: true }, input);
      press({ key: " ", code: "Space", altKey: true }, input);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should pass Alt with a key that types nothing to commands", () => {
      const handler = bind({ "result.plot": ["Alt+Enter"], rename: ["Alt+F2"] });
      press({ key: "Enter", code: "Enter", altKey: true }, input);
      press({ key: "F2", code: "F2", altKey: true }, input);
      expect(handler.mock.calls).toEqual([["result.plot"], ["rename"]]);
    });

    it("should pass other Mod chords and Escape to commands", () => {
      const handler = bind({ "palette.open": ["Mod+P"], close: ["Escape"] });
      press({ key: "p", code: "KeyP", ctrlKey: true }, input);
      press({ key: "Escape", code: "Escape" }, input);
      expect(handler.mock.calls).toEqual([["palette.open"], ["close"]]);
    });
  });

  describe("reachesCommandsInField", () => {
    it.each(["Mod+P", "Mod+Shift+P", "Escape", "Alt+Enter", "Alt+F2", "Mod+K Mod+S"])(
      "should pass %s to the commands",
      (text) => {
        expect(Shortcut.reachesCommandsInField(Shortcut.parse(text))).toBe(true);
      },
    );

    it.each([
      "K",
      "Shift+N",
      "F13",
      "Control+K",
      "Alt+K",
      "Alt+ArrowLeft",
      "Mod+A",
      "Mod+C",
      "Mod+Shift+Z",
      "Mod+ArrowLeft",
      "Mod+Backspace",
      "Mod+K S",
    ])("should keep %s in the field", (text) => {
      expect(Shortcut.reachesCommandsInField(Shortcut.parse(text))).toBe(false);
    });
  });

  describe("sequences", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("should run a sequence on its last chord and show the pending chords", () => {
      const handler = vi.fn();
      const { result } = renderHook(
        () => {
          Shortcut.useCommand("go.home", handler);
          return Shortcut.usePending();
        },
        {
          wrapper: ({ children }) => (
            <Shortcut.Provider bindings={{ "go.home": ["G H"] }} os="Windows">
              {children}
            </Shortcut.Provider>
          ),
        },
      );
      expect(press({ key: "g", code: "KeyG" })).toBe(false);
      expect(Shortcut.format(result.current)).toBe("G");
      expect(handler).not.toHaveBeenCalled();
      press({ key: "h", code: "KeyH" });
      expect(handler).toHaveBeenCalledOnce();
      expect(result.current).toEqual([]);
    });

    it("should run the longest binding a press completes", () => {
      const handler = bind({ "toolbar.open": ["C"], "toolbar.pin": ["C C"] });
      press({ key: "c", code: "KeyC" });
      press({ key: "c", code: "KeyC" });
      expect(handler.mock.calls).toEqual([["toolbar.open"], ["toolbar.pin"]]);
    });

    it("should block the default of a held last chord of a sequence", () => {
      const handler = bind({ save: ["Mod+K Mod+S"] });
      press({ key: "k", code: "KeyK", ctrlKey: true });
      expect(press({ key: "s", code: "KeyS", ctrlKey: true })).toBe(false);
      expect(press({ key: "s", code: "KeyS", ctrlKey: true, repeat: true })).toBe(
        false,
      );
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should run a chord bound alone that breaks a sequence", () => {
      const handler = bind({ "go.home": ["G H"], "palette.open": ["Mod+P"] });
      press({ key: "g", code: "KeyG" });
      press({ key: "p", code: "KeyP", ctrlKey: true });
      press({ key: "h", code: "KeyH" });
      expect(handler.mock.calls).toEqual([["palette.open"]]);
    });

    it("should start over after a press that continues nothing", () => {
      const handler = bind({ "go.home": ["G H"] });
      press({ key: "g", code: "KeyG" });
      press({ key: "x", code: "KeyX" });
      press({ key: "h", code: "KeyH" });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should not render a reader of the context again while a sequence waits", () => {
      const { Counted, counts } = createRenderCounter();
      const Reader = (): ReactNode => {
        Shortcut.useContext();
        return null;
      };
      render(
        <Shortcut.Provider bindings={{ "go.home": ["G H"] }} os="Windows">
          <Provides command="go.home" handler={vi.fn()} />
          <Counted id="reader">
            <Reader />
          </Counted>
        </Shortcut.Provider>,
      );
      press({ key: "g", code: "KeyG" });
      press({ key: "h", code: "KeyH" });
      expect(counts.get("reader")).toBeUndefined();
    });

    it("should not render again for a press that starts nothing", () => {
      let renders = 0;
      renderHook(
        () => {
          renders++;
          return Shortcut.usePending();
        },
        {
          wrapper: ({ children }) => (
            <Shortcut.Provider bindings={{ "go.home": ["G H"] }} os="Windows">
              {children}
            </Shortcut.Provider>
          ),
        },
      );
      const before = renders;
      press({ key: "x", code: "KeyX" });
      press({ key: "ArrowDown", code: "ArrowDown" });
      expect(renders).toBe(before);
    });

    it("should start over once the sequence times out", () => {
      const handler = bind({ "go.home": ["G H"] });
      press({ key: "g", code: "KeyG" });
      act(() => {
        vi.advanceTimersByTime(Shortcut.SEQUENCE_TIMEOUT.milliseconds);
      });
      press({ key: "h", code: "KeyH" });
      expect(handler).not.toHaveBeenCalled();
    });

    it("should start over when the window loses focus", () => {
      const handler = bind({ "go.home": ["G H"] });
      press({ key: "g", code: "KeyG" });
      act(() => {
        window.dispatchEvent(new Event("blur"));
      });
      press({ key: "h", code: "KeyH" });
      expect(handler).not.toHaveBeenCalled();
    });
  });

  describe("areas", () => {
    // Renders the areas and returns a function that renders them again.
    const renderAreas = (
      ui: ReactElement,
      bindings: Record<string, string[]> = { close: ["Escape"] },
    ): ((next: ReactElement) => void) => {
      const wrap = (child: ReactElement): ReactElement => (
        <Shortcut.Provider bindings={bindings} os="Windows">
          {child}
        </Shortcut.Provider>
      );
      const { rerender } = render(wrap(ui));
      return (next) => rerender(wrap(next));
    };
    const escape = (): boolean => press({ key: "Escape", code: "Escape" });

    it("should run the command of the deepest active area", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      renderAreas(
        <Provides command="close" handler={outer}>
          <Shortcut.Area active>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Provides>,
      );
      escape();
      expect(inner).toHaveBeenCalledOnce();
      expect(outer).not.toHaveBeenCalled();
    });

    it("should pass over an area inside an inactive one", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      renderAreas(
        <Provides command="close" handler={outer}>
          <Shortcut.Area active={false}>
            <Shortcut.Area active>
              <Provides command="close" handler={inner} />
            </Shortcut.Area>
          </Shortcut.Area>
        </Provides>,
      );
      escape();
      expect(outer).toHaveBeenCalledOnce();
      expect(inner).not.toHaveBeenCalled();
    });

    it("should run the area mounted last at equal depth", () => {
      const first = vi.fn();
      const last = vi.fn();
      renderAreas(
        <>
          <Shortcut.Area active>
            <Provides command="close" handler={first} />
          </Shortcut.Area>
          <Shortcut.Area active>
            <Provides command="close" handler={last} />
          </Shortcut.Area>
        </>,
      );
      escape();
      expect(last).toHaveBeenCalledOnce();
      expect(first).not.toHaveBeenCalled();
    });

    it("should rank areas by when they mounted, not when they provided", () => {
      const first = vi.fn();
      const last = vi.fn();
      const ui = (late: boolean): ReactElement => (
        <>
          <Shortcut.Area active>
            {late && <Provides command="close" handler={first} />}
          </Shortcut.Area>
          <Shortcut.Area active>
            <Provides command="close" handler={last} />
          </Shortcut.Area>
        </>
      );
      const rerender = renderAreas(ui(false));
      rerender(ui(true));
      escape();
      expect(last).toHaveBeenCalledOnce();
      expect(first).not.toHaveBeenCalled();
    });

    it("should follow an area that becomes inactive after it mounts", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      const ui = (active: boolean): ReactElement => (
        <Provides command="close" handler={outer}>
          <Shortcut.Area active={active}>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Provides>
      );
      const rerender = renderAreas(ui(true));
      rerender(ui(false));
      escape();
      expect(outer).toHaveBeenCalledOnce();
      expect(inner).not.toHaveBeenCalled();
    });

    it("should read an area's active getter when the key runs", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      let focused = false;
      renderAreas(
        <Provides command="close" handler={outer}>
          <Shortcut.Area active={() => focused}>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Provides>,
      );
      escape();
      expect(outer).toHaveBeenCalledOnce();
      focused = true;
      escape();
      expect(inner).toHaveBeenCalledOnce();
      expect(outer).toHaveBeenCalledOnce();
    });

    it("should give a key to the overlay opened last over a deeper one", () => {
      const dialog = vi.fn();
      const menu = vi.fn();
      const ui = (menuOpen: boolean): ReactElement => (
        <>
          <Shortcut.Area active>
            <Shortcut.Area active overlay>
              <Provides command="close" handler={dialog} />
            </Shortcut.Area>
          </Shortcut.Area>
          {menuOpen && (
            <Shortcut.Area active overlay>
              <Provides command="close" handler={menu} />
            </Shortcut.Area>
          )}
        </>
      );
      const rerender = renderAreas(ui(false));
      rerender(ui(true));
      escape();
      expect(menu).toHaveBeenCalledOnce();
      expect(dialog).not.toHaveBeenCalled();
    });

    it("should give a key to an overlay over a deeper area of the page", () => {
      const page = vi.fn();
      const overlay = vi.fn();
      renderAreas(
        <>
          <Shortcut.Area active>
            <Shortcut.Area active>
              <Provides command="close" handler={page} />
            </Shortcut.Area>
          </Shortcut.Area>
          <Shortcut.Area active overlay>
            <Provides command="close" handler={overlay} />
          </Shortcut.Area>
        </>,
      );
      escape();
      expect(overlay).toHaveBeenCalledOnce();
      expect(page).not.toHaveBeenCalled();
    });

    it("should give a key to an overlay inside another that opens with it", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      renderAreas(
        <Shortcut.Area active overlay>
          <Provides command="close" handler={outer} />
          <Shortcut.Area active overlay>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Shortcut.Area>,
      );
      escape();
      expect(inner).toHaveBeenCalledOnce();
      expect(outer).not.toHaveBeenCalled();
    });

    it("should give a key to the deepest area inside an overlay", () => {
      const overlay = vi.fn();
      const field = vi.fn();
      renderAreas(
        <Shortcut.Area active overlay>
          <Provides command="close" handler={overlay} />
          <Shortcut.Area active>
            <Provides command="close" handler={field} />
          </Shortcut.Area>
        </Shortcut.Area>,
      );
      escape();
      expect(field).toHaveBeenCalledOnce();
      expect(overlay).not.toHaveBeenCalled();
    });

    describe("plain keys over an overlay", () => {
      const KEYS = {
        page: ["R", "G H", "Mod+K H"],
        dialog: ["X"],
        save: ["Mod+S"],
      };

      interface OverPageProps extends PropsWithChildren {
        run: (command: string) => void;
        open?: boolean;
      }

      const OverPage = ({ run, open = true, children }: OverPageProps) => (
        <Shortcut.Provider bindings={KEYS} os="Windows">
          <Provides command="page" handler={() => run("page")} />
          <Provides command="save" handler={() => run("save")} />
          {open && (
            <Shortcut.Area active overlay>
              <Provides command="dialog" handler={() => run("dialog")} />
              {children}
            </Shortcut.Area>
          )}
        </Shortcut.Provider>
      );

      it("should not run a command of the page behind the overlay", () => {
        const run = vi.fn();
        render(<OverPage run={run} />);
        expect(press({ key: "r", code: "KeyR" })).toBe(true);
        press({ key: "R", code: "KeyR", shiftKey: true });
        expect(run).not.toHaveBeenCalled();
      });

      it.each([
        { name: "G", init: { key: "g", code: "KeyG" } },
        { name: "Mod+K", init: { key: "k", code: "KeyK", ctrlKey: true } },
      ])("should not start a sequence of the page on $name", ({ init }) => {
        const run = vi.fn();
        render(<OverPage run={run} />);
        expect(press(init)).toBe(true);
        press({ key: "h", code: "KeyH" });
        expect(run).not.toHaveBeenCalled();
      });

      it("should stop a held key of the page once the overlay opens", () => {
        const run = vi.fn();
        const Held = ({ open }: { open: boolean }): ReactElement => (
          <Shortcut.Provider bindings={KEYS} os="Windows">
            <Shortcut.Handler command="page" onRun={run} repeat />
            {open && (
              <Shortcut.Area active overlay>
                {null}
              </Shortcut.Area>
            )}
          </Shortcut.Provider>
        );
        const { rerender } = render(<Held open={false} />);
        press({ key: "r", code: "KeyR" });
        press({ key: "r", code: "KeyR", repeat: true });
        expect(run).toHaveBeenCalledTimes(2);
        rerender(<Held open />);
        press({ key: "r", code: "KeyR", repeat: true });
        expect(run).toHaveBeenCalledTimes(2);
      });

      it("should run a command of the overlay", () => {
        const run = vi.fn();
        render(<OverPage run={run} />);
        press({ key: "x", code: "KeyX" });
        expect(run).toHaveBeenCalledExactlyOnceWith("dialog");
      });

      it("should run a command of the page on a key with a modifier", () => {
        const run = vi.fn();
        render(<OverPage run={run} />);
        press({ key: "s", code: "KeyS", ctrlKey: true });
        expect(run).toHaveBeenCalledExactlyOnceWith("save");
      });

      it("should run a command of the page again once the overlay closes", () => {
        const run = vi.fn();
        const { rerender } = render(<OverPage run={run} />);
        rerender(<OverPage run={run} open={false} />);
        press({ key: "r", code: "KeyR" });
        expect(run).toHaveBeenCalledExactlyOnceWith("page");
      });

      it("should not run a command of an overlay under the one on top", () => {
        const run = vi.fn();
        render(
          <OverPage run={run}>
            <Shortcut.Area active overlay>
              {null}
            </Shortcut.Area>
          </OverPage>,
        );
        press({ key: "x", code: "KeyX" });
        expect(run).not.toHaveBeenCalled();
      });

      it("should run a command of the page while the overlay is not active", () => {
        const run = vi.fn();
        render(
          <Shortcut.Provider bindings={KEYS} os="Windows">
            <Provides command="page" handler={() => run("page")} />
            <Shortcut.Area active={false} overlay>
              {null}
            </Shortcut.Area>
          </Shortcut.Provider>,
        );
        press({ key: "r", code: "KeyR" });
        expect(run).toHaveBeenCalledExactlyOnceWith("page");
      });

      it("should still name the command of the page that a key is bound to", () => {
        const names: (string | undefined)[] = [];
        const Reader = (): null => {
          const { commandOf } = Shortcut.useContext();
          useEffect(() => {
            names.push(commandOf(Shortcut.parse("R")));
          });
          return null;
        };
        render(
          <OverPage run={vi.fn()}>
            <Reader />
          </OverPage>,
        );
        expect(names.at(-1)).toBe("page");
      });
    });

    it("should give a key to the next area while an area's keys are off", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      let focused = false;
      renderAreas(
        <Provides command="close" handler={outer}>
          <Shortcut.Area active keysActive={() => focused}>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Provides>,
      );
      escape();
      expect(outer).toHaveBeenCalledOnce();
      expect(inner).not.toHaveBeenCalled();
      focused = true;
      escape();
      expect(inner).toHaveBeenCalledOnce();
    });

    it("should turn off the keys of the areas inside one whose keys are off", () => {
      const inner = vi.fn();
      renderAreas(
        <Shortcut.Area active keysActive={false}>
          <Shortcut.Area active>
            <Provides command="close" handler={inner} />
          </Shortcut.Area>
        </Shortcut.Area>,
      );
      expect(escape()).toBe(true);
      expect(inner).not.toHaveBeenCalled();
    });

    it("should stop running a command once its provider unmounts", () => {
      const outer = vi.fn();
      const inner = vi.fn();
      const ui = (mounted: boolean): ReactElement => (
        <Provides command="close" handler={outer}>
          {mounted && (
            <Shortcut.Area active>
              <Provides command="close" handler={inner} />
            </Shortcut.Area>
          )}
        </Provides>
      );
      const rerender = renderAreas(ui(true));
      rerender(ui(false));
      escape();
      expect(outer).toHaveBeenCalledOnce();
      expect(inner).not.toHaveBeenCalled();
    });

    it("should pick the deepest area across commands that share a key", () => {
      const exitFocus = vi.fn();
      const closeModal = vi.fn();
      renderAreas(
        <Provides command="focus.exit" handler={exitFocus}>
          <Shortcut.Area active>
            <Provides command="modal.close" handler={closeModal} />
          </Shortcut.Area>
        </Provides>,
        { "focus.exit": ["Escape"], "modal.close": ["Escape"] },
      );
      escape();
      expect(closeModal).toHaveBeenCalledOnce();
      expect(exitFocus).not.toHaveBeenCalled();
    });

    describe("focus", () => {
      interface FocusAreasProps {
        item: () => void;
        tab: () => void;
      }

      // An item area that needs the focus, beside a deeper tab area that does not.
      const FocusAreas = ({ item, tab }: FocusAreasProps): ReactElement => {
        const ref = useRef<HTMLDivElement>(null);
        return (
          <>
            <Shortcut.Area active focus={ref}>
              <div ref={ref}>
                <button type="button">item</button>
              </div>
              <Provides command="item.rename" handler={item} />
            </Shortcut.Area>
            <Shortcut.Area active>
              <Shortcut.Area active>
                <Provides command="tab.rename" handler={tab} />
              </Shortcut.Area>
            </Shortcut.Area>
            <button type="button">outside</button>
          </>
        );
      };

      const BINDINGS = { "item.rename": ["Escape"], "tab.rename": ["Escape"] };

      const focus = (name: string): void => {
        const button = Array.from(document.querySelectorAll("button")).find(
          (b) => b.textContent === name,
        );
        act(() => button?.focus());
      };

      it("should run the command of an area that holds the focus over a deeper one", () => {
        const item = vi.fn();
        const tab = vi.fn();
        renderAreas(<FocusAreas item={item} tab={tab} />, BINDINGS);
        focus("item");
        escape();
        expect(item).toHaveBeenCalledOnce();
        expect(tab).not.toHaveBeenCalled();
      });

      it("should provide no commands while the focus is outside its element", () => {
        const item = vi.fn();
        const tab = vi.fn();
        renderAreas(<FocusAreas item={item} tab={tab} />, {
          "item.rename": ["Escape"],
        });
        focus("outside");
        expect(escape()).toBe(true);
        expect(item).not.toHaveBeenCalled();
      });

      it("should give a key to an overlay over an area that holds the focus", () => {
        const item = vi.fn();
        const tab = vi.fn();
        const overlay = vi.fn();
        renderAreas(
          <>
            <FocusAreas item={item} tab={tab} />
            <Shortcut.Area active overlay>
              <Provides command="overlay.close" handler={overlay} />
            </Shortcut.Area>
          </>,
          { ...BINDINGS, "overlay.close": ["Escape"] },
        );
        focus("item");
        escape();
        expect(overlay).toHaveBeenCalledOnce();
        expect(item).not.toHaveBeenCalled();
      });

      it("should give a key to an overlay that took the focus from its area", () => {
        const palette = vi.fn();
        const menu = vi.fn();
        // A menu opened from a palette whose keys need the focus in its field.
        const PaletteMenu = (): ReactElement => {
          const ref = useRef<HTMLInputElement>(null);
          return (
            <Shortcut.Area active overlay>
              <Provides command="palette.close" handler={palette} />
              <Shortcut.Area active focus={ref}>
                <input ref={ref} />
                <Shortcut.Area active overlay>
                  <Provides command="menu.close" handler={menu} />
                  <button type="button">menu</button>
                </Shortcut.Area>
              </Shortcut.Area>
            </Shortcut.Area>
          );
        };
        renderAreas(<PaletteMenu />, {
          "palette.close": ["Escape"],
          "menu.close": ["Escape"],
        });
        focus("menu");
        escape();
        expect(menu).toHaveBeenCalledOnce();
        expect(palette).not.toHaveBeenCalled();
      });
    });

    it("should leave a press that no active area provides to the page", () => {
      renderAreas(
        <Shortcut.Area active={false}>
          <Provides command="close" handler={vi.fn()} />
        </Shortcut.Area>,
      );
      expect(escape()).toBe(true);
    });
  });

  describe("useKeysActive", () => {
    const keysActive = (wrapper?: (props: PropsWithChildren) => ReactElement) =>
      renderHook(() => Shortcut.useKeysActive(), { wrapper }).result.current();

    it("should let keys through outside a provider", () => {
      expect(keysActive()).toBe(true);
    });

    it("should let keys through inside active areas", () => {
      expect(
        keysActive(({ children }) => (
          <Shortcut.Provider>
            <Shortcut.Area active>{children}</Shortcut.Area>
          </Shortcut.Provider>
        )),
      ).toBe(true);
    });

    it("should hold keys back inside an inactive area around the caller", () => {
      expect(
        keysActive(({ children }) => (
          <Shortcut.Provider>
            <Shortcut.Area active={false}>
              <Shortcut.Area active>{children}</Shortcut.Area>
            </Shortcut.Area>
          </Shortcut.Provider>
        )),
      ).toBe(false);
    });

    it("should hold keys back inside an area that takes no keys", () => {
      expect(
        keysActive(({ children }) => (
          <Shortcut.Provider>
            <Shortcut.Area active keysActive={false}>
              {children}
            </Shortcut.Area>
          </Shortcut.Provider>
        )),
      ).toBe(false);
    });
  });

  describe("useContext", () => {
    const setup = (active: boolean) => {
      const handler = vi.fn();
      const { result } = renderHook(Shortcut.useContext, {
        wrapper: ({ children }) => (
          <Shortcut.Provider
            bindings={{ "palette.open": ["Mod+P", "F1"] }}
            os="Windows"
          >
            <Shortcut.Area active={active}>
              <Provides command="palette.open" handler={handler} />
            </Shortcut.Area>
            {children}
          </Shortcut.Provider>
        ),
      });
      return { handler, context: result.current };
    };

    it("should run a command that an active area provides", () => {
      const { handler, context } = setup(true);
      expect(context.available("palette.open")).toBe(true);
      expect(context.run("palette.open")).toBe(true);
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should not run a command that no active area provides", () => {
      const { handler, context } = setup(false);
      expect(context.available("palette.open")).toBe(false);
      expect(context.run("palette.open")).toBe(false);
      expect(context.run("palette.close")).toBe(false);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should run a command whose area has its keys off", () => {
      const handler = vi.fn();
      const { result } = renderHook(Shortcut.useContext, {
        wrapper: ({ children }) => (
          <Shortcut.Provider bindings={{ "palette.open": ["Mod+P"] }} os="Windows">
            <Shortcut.Area active keysActive={false}>
              <Provides command="palette.open" handler={handler} />
            </Shortcut.Area>
            {children}
          </Shortcut.Provider>
        ),
      });
      expect(result.current.available("palette.open")).toBe(true);
      expect(result.current.run("palette.open")).toBe(true);
      expect(handler).toHaveBeenCalledOnce();
      expect(press({ key: "p", code: "KeyP", ctrlKey: true })).toBe(true);
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should run the key handler for a key, and the handler from the context", () => {
      const handler = vi.fn();
      const onKey = vi.fn();
      const ProvidesOnKey = (): null => {
        Shortcut.useCommand("palette.open", handler, { onKey });
        return null;
      };
      const { result } = renderHook(Shortcut.useContext, {
        wrapper: ({ children }) => (
          <Shortcut.Provider bindings={{ "palette.open": ["Mod+P"] }} os="Windows">
            <ProvidesOnKey />
            {children}
          </Shortcut.Provider>
        ),
      });
      expect(press({ key: "p", code: "KeyP", ctrlKey: true })).toBe(false);
      expect(onKey).toHaveBeenCalledOnce();
      expect(handler).not.toHaveBeenCalled();
      expect(result.current.run("palette.open")).toBe(true);
      expect(handler).toHaveBeenCalledOnce();
      expect(onKey).toHaveBeenCalledOnce();
    });

    it("should return the bindings of a command", () => {
      const { context } = setup(true);
      expect(context.bindings("palette.open").map(Shortcut.format)).toEqual([
        "Mod+P",
        "F1",
      ]);
      expect(context.bindings("palette.close")).toEqual([]);
    });

    it("should return the bindings of every command, the defaults included", () => {
      const all = setup(true).context.allBindings();
      expect(all.get("palette.open")?.map(Shortcut.format)).toEqual(["Mod+P", "F1"]);
      expect(all.get(Shortcut.CANCEL_COMMAND)?.map(Shortcut.format)).toEqual([
        "Escape",
      ]);
      expect(all.has("palette.close")).toBe(false);
    });

    it("should return the same bindings until they change", () => {
      let context: Shortcut.ContextValue | undefined;
      const Capture = (): null => {
        context = Shortcut.useContext();
        return null;
      };
      const withBindings = (bindings: Record<string, string[]>) => (
        <Shortcut.Provider bindings={bindings} os="Windows">
          <Capture />
        </Shortcut.Provider>
      );
      const bindings = { "palette.open": ["Mod+P"] };
      const { rerender } = render(withBindings(bindings));
      const first = context?.allBindings();
      rerender(withBindings(bindings));
      expect(context?.allBindings()).toBe(first);
      rerender(withBindings({ "palette.open": ["Mod+J"] }));
      expect(context?.allBindings()).not.toBe(first);
      expect(context?.allBindings().get("palette.open")?.map(Shortcut.format)).toEqual([
        "Mod+J",
      ]);
    });

    it("should name the command that a binding runs now", () => {
      const { result } = renderHook(Shortcut.useContext, {
        wrapper: ({ children }) => (
          <Shortcut.Provider
            bindings={{ "window.close": ["Mod+W"], "tab.close": ["Mod+W"] }}
            os="Windows"
          >
            <Shortcut.Area active>
              <Provides command="window.close" handler={vi.fn()} />
              <Shortcut.Area active>
                <Provides command="tab.close" handler={vi.fn()} />
              </Shortcut.Area>
            </Shortcut.Area>
            {children}
          </Shortcut.Provider>
        ),
      });
      expect(result.current.commandOf(Shortcut.parse("Mod+W"))).toBe("tab.close");
    });

    it("should skip an area whose keys are off when it names a command", () => {
      const { result } = renderHook(Shortcut.useContext, {
        wrapper: ({ children }) => (
          <Shortcut.Provider
            bindings={{ "window.close": ["Mod+W"], "tab.close": ["Mod+W"] }}
            os="Windows"
          >
            <Shortcut.Area active>
              <Provides command="window.close" handler={vi.fn()} />
              <Shortcut.Area active keysActive={false}>
                <Provides command="tab.close" handler={vi.fn()} />
              </Shortcut.Area>
            </Shortcut.Area>
            {children}
          </Shortcut.Provider>
        ),
      });
      expect(result.current.commandOf(Shortcut.parse("Mod+W"))).toBe("window.close");
    });

    it("should call a change handler when an area starts or stops providing", () => {
      const onChange = vi.fn();
      let stop: (() => void) | undefined;
      const Probe = (): null => {
        const { onChange: subscribe } = Shortcut.useContext();
        stop ??= subscribe(onChange);
        return null;
      };
      const tree = (provides: boolean): ReactElement => (
        <Shortcut.Provider bindings={{ "palette.open": ["Mod+P"] }} os="Windows">
          <Probe />
          {provides && <Provides command="palette.open" handler={vi.fn()} />}
        </Shortcut.Provider>
      );
      const { rerender } = render(tree(false));
      expect(onChange).not.toHaveBeenCalled();
      rerender(tree(true));
      expect(onChange).toHaveBeenCalledOnce();
      rerender(tree(false));
      expect(onChange).toHaveBeenCalledTimes(2);
      stop?.();
      rerender(tree(true));
      expect(onChange).toHaveBeenCalledTimes(2);
    });

    it("should name no command for a binding that no active area provides", () => {
      const { context } = setup(false);
      expect(context.commandOf(Shortcut.parse("Mod+P"))).toBeUndefined();
      expect(context.commandOf(Shortcut.parse("Mod+Q"))).toBeUndefined();
    });
  });

  describe("Text", () => {
    const capName = (cap: Element): string =>
      cap
        .querySelector("svg")
        ?.getAttribute("class")
        ?.match(/--(?:keyboard-)?(\w+)/)?.[1] ??
      cap.textContent ??
      "";

    const renderText = (
      bindings: Record<string, string[]>,
      text: ReactElement,
      os: runtime.OS = "Windows",
    ): HTMLElement =>
      render(
        <Shortcut.Provider bindings={bindings} os={os}>
          {text}
        </Shortcut.Provider>,
      ).container;

    const capsOf = (container: HTMLElement): string[] =>
      Array.from(container.querySelectorAll(".lyra-text--keyboard"), capName);

    const ALL = { find: ["Mod+Control+Alt+Shift+K"] };

    it("should follow Apple's order and symbols on macOS", () => {
      const c = renderText(ALL, <Shortcut.Text command="find" />, "macOS");
      expect(capsOf(c)).toEqual(["control", "option", "shift", "command", "K"]);
    });

    it("should spell out modifiers on Windows, with Control as Ctrl once", () => {
      const c = renderText(ALL, <Shortcut.Text command="find" />, "Windows");
      expect(capsOf(c)).toEqual(["Ctrl", "Alt", "Shift", "K"]);
    });

    it("should print only the first binding", () => {
      const c = renderText(
        { open: ["Mod+P", "F1"] },
        <Shortcut.Text command="open" />,
        "Linux",
      );
      expect(capsOf(c)).toEqual(["Ctrl", "P"]);
    });

    it("should print each chord of a sequence as its own chip", () => {
      const c = renderText({ go: ["G D"] }, <Shortcut.Text command="go" />, "Windows");
      expect(c.querySelectorAll(".lyra-shortcut__keys")).toHaveLength(2);
      expect(c.textContent).toBe("GthenD");
    });

    it("should name keys the way each platform labels them", () => {
      const keys = { back: ["Backspace"], plus: ["Mod+Plus"], esc: ["Escape"] };
      const mac = renderText(keys, <Shortcut.Text command="back" />, "macOS");
      expect(mac.textContent).toBe("⌫");
      const windows = renderText(keys, <Shortcut.Text command="back" />, "Windows");
      expect(windows.textContent).toBe("Backspace");
      const plus = renderText(keys, <Shortcut.Text command="plus" />, "Windows");
      expect(capsOf(plus)).toEqual(["Ctrl", "+"]);
      const esc = renderText(keys, <Shortcut.Text command="esc" />, "Windows");
      expect(esc.textContent).toBe("Esc");
    });

    it("should show only the label of a command with no binding", () => {
      const labeled = renderText(
        {},
        <Shortcut.Text command="close">Close</Shortcut.Text>,
      );
      expect(labeled.textContent).toBe("Close");
      expect(labeled.querySelector(".lyra-shortcut__keys")).toBeNull();
      const bare = renderText({}, <Shortcut.Text command="close" />);
      expect(bare.innerHTML).toBe("");
    });

    it("should print the keys of the platform it is given", () => {
      const keys = { find: ["Mod+Shift+K"] };
      const mac = renderText(keys, <Shortcut.Text command="find" os="macOS" />);
      expect(capsOf(mac)).toEqual(["shift", "command", "K"]);
      const windows = renderText(
        keys,
        <Shortcut.Text command="find" os="Windows" />,
        "macOS",
      );
      expect(capsOf(windows)).toEqual(["Ctrl", "Shift", "K"]);
    });

    it("should print a given binding, with Click as a mouse glyph", () => {
      const click: Shortcut.Chord = {
        key: "Click",
        mod: true,
        control: false,
        alt: false,
        shift: false,
      };
      const mac = renderText({}, <Shortcut.Text binding={[click]} />, "macOS");
      expect(capsOf(mac)).toEqual(["command", "click"]);
      const windows = renderText({}, <Shortcut.Text binding={[click]} />, "Windows");
      expect(capsOf(windows)).toEqual(["Ctrl", "click"]);
    });

    it("should name the two-word gestures in words", () => {
      const binding = Shortcut.parse("Shift+MiddleDrag");
      const c = renderText({}, <Shortcut.Text binding={binding} />, "Windows");
      expect(capsOf(c)).toEqual(["Shift", "Middle drag"]);
      const right = renderText(
        {},
        <Shortcut.Text binding={Shortcut.parse("RightClick")} />,
        "macOS",
      );
      expect(capsOf(right)).toEqual(["Right click"]);
    });

    it("should print a lone modifier as one key", () => {
      const shift = Shortcut.parse("Shift");
      const mac = renderText({}, <Shortcut.Text binding={shift} />, "macOS");
      expect(capsOf(mac)).toEqual(["shift"]);
      const windows = renderText({}, <Shortcut.Text binding={shift} />, "Windows");
      expect(capsOf(windows)).toEqual(["Shift"]);
      const mod = renderText(
        {},
        <Shortcut.Text binding={Shortcut.parse("Mod")} />,
        "Windows",
      );
      expect(capsOf(mod)).toEqual(["Ctrl"]);
    });
  });

  describe("defaults", () => {
    const renderCancel = (bindings: Record<string, string[]>): Mock => {
      const handler = vi.fn();
      render(
        <Shortcut.Provider bindings={bindings} os="Windows">
          <Provides command={Shortcut.CANCEL_COMMAND} handler={handler} />
        </Shortcut.Provider>,
      );
      return handler;
    };

    it("should bind cancel to Escape", () => {
      const handler = renderCancel({});
      press({ key: "Escape", code: "Escape" });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should bind submit to Mod+Enter, in a text field too", () => {
      const handler = vi.fn();
      render(
        <Shortcut.Provider os="Windows">
          <Provides command={Shortcut.SUBMIT_COMMAND} handler={handler} />
        </Shortcut.Provider>,
      );
      const input = document.body.appendChild(document.createElement("input"));
      press({ key: "Enter", code: "Enter" }, input);
      expect(handler).not.toHaveBeenCalled();
      press({ key: "Enter", code: "Enter", ctrlKey: true }, input);
      expect(handler).toHaveBeenCalledOnce();
      input.remove();
    });

    it.each([
      { command: Shortcut.COPY_COMMAND, key: "c" },
      { command: Shortcut.CUT_COMMAND, key: "x" },
      { command: Shortcut.PASTE_COMMAND, key: "v" },
    ])(
      "should leave Mod+$key to the page when no area provides $command",
      ({ command, key }) => {
        const { result } = renderHook(() => Shortcut.useContext(), {
          wrapper: ({ children }) => (
            <Shortcut.Provider os="Windows">{children}</Shortcut.Provider>
          ),
        });
        expect(result.current.bindings(command)).toHaveLength(1);
        const code = `Key${key.toUpperCase()}`;
        expect(press({ key, code, ctrlKey: true })).toBe(true);
      },
    );

    it("should let the host replace the keys of cancel", () => {
      const handler = renderCancel({ [Shortcut.CANCEL_COMMAND]: ["Mod+."] });
      press({ key: "Escape", code: "Escape" });
      expect(handler).not.toHaveBeenCalled();
      press({ key: ".", code: "Period", ctrlKey: true });
      expect(handler).toHaveBeenCalledOnce();
    });

    it("should run nothing outside a Provider", () => {
      const handler = vi.fn();
      const { result } = renderHook(() => {
        Shortcut.useCommand("close", handler);
        return Shortcut.useContext();
      });
      expect(result.current.run("close")).toBe(false);
      expect(result.current.bindings("close")).toEqual([]);
      expect(result.current.allBindings().size).toBe(0);
      press({ key: "Escape", code: "Escape" });
      expect(handler).not.toHaveBeenCalled();
    });
  });
});
