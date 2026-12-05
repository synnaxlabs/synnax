// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers as PTriggers } from "@synnaxlabs/lyra/triggers";
import { act, fireEvent, render, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Triggers } from "@/app/triggers";
import { Session } from "@/session";
import { createConsoleWrapper } from "@/testutil";

const CONTROL = "ControlLeft";

const hold = (...codes: string[]): void =>
  codes.forEach((code) => fireEvent.keyDown(window, { code }));

const release = (...codes: string[]): void =>
  [...codes].reverse().forEach((code) => fireEvent.keyUp(window, { code }));

const pressEscape = () => {
  fireEvent.keyDown(window, { key: "Escape", code: "Escape" });
  fireEvent.keyUp(window, { key: "Escape", code: "Escape" });
};

const renderTriggers = async () => {
  const { wrapper: Console, store } = await createConsoleWrapper({ client: null });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <PTriggers.Provider>{children}</PTriggers.Provider>
    </Console>
  );
  Wrapper.displayName = "Wrapper";
  const { result } = renderHook(
    () => {
      Triggers.use();
      return { isOverlaid: Session.Panel.useGetIsOverlaid() };
    },
    { wrapper: Wrapper },
  );
  return { result, store };
};

describe("app/triggers", () => {
  beforeEach(() => {
    mocks.engine = "web";
  });

  describe("escape", () => {
    it("should stop overlaying the focused tab", async () => {
      const { result, store } = await renderTriggers();
      act(() => void store.dispatch(Session.Panel.startOverlaying({})));
      expect(result.current.isOverlaid()).toBe(true);
      act(pressEscape);
      expect(result.current.isOverlaid()).toBe(false);
    });

    it("should stop overlaying when a first press was claimed elsewhere", async () => {
      const { result, store } = await renderTriggers();
      // A code editor claims the first press to blur itself, so the press that reaches
      // the overlay is the second of a pair and arrives as a double trigger.
      act(pressEscape);
      act(() => void store.dispatch(Session.Panel.startOverlaying({})));
      act(pressEscape);
      expect(result.current.isOverlaid()).toBe(false);
    });
  });

  describe("prevent default", () => {
    it("should prevent the browser defaults for group and ungroup", () => {
      render(<PTriggers.Provider {...Triggers.PROVIDER_PROPS} />);
      hold(CONTROL);
      // fireEvent returns false when a listener called preventDefault.
      expect(fireEvent.keyDown(window, { code: "KeyG", ctrlKey: true })).toBe(false);
      release("KeyG");
      hold("ShiftLeft");
      expect(
        fireEvent.keyDown(window, { code: "KeyG", ctrlKey: true, shiftKey: true }),
      ).toBe(false);
      release(CONTROL, "ShiftLeft", "KeyG");
    });

    it("should prevent the print default of the palette keys", () => {
      render(<PTriggers.Provider {...Triggers.PROVIDER_PROPS} />);
      hold(CONTROL);
      expect(fireEvent.keyDown(window, { code: "KeyP", ctrlKey: true })).toBe(false);
      release("KeyP");
      hold("ShiftLeft");
      expect(
        fireEvent.keyDown(window, { code: "KeyP", ctrlKey: true, shiftKey: true }),
      ).toBe(false);
      release(CONTROL, "ShiftLeft", "KeyP");
    });

    it("should prevent the browser defaults for copy and paste properties", () => {
      render(<PTriggers.Provider {...Triggers.PROVIDER_PROPS} />);
      hold(CONTROL, "AltLeft");
      const held = { ctrlKey: true, altKey: true };
      expect(fireEvent.keyDown(window, { code: "KeyC", ...held })).toBe(false);
      release("KeyC");
      expect(fireEvent.keyDown(window, { code: "KeyV", ...held })).toBe(false);
      release(CONTROL, "AltLeft", "KeyV");
    });

    it("should leave unlisted combinations alone", () => {
      render(<PTriggers.Provider {...Triggers.PROVIDER_PROPS} />);
      hold(CONTROL);
      expect(fireEvent.keyDown(window, { code: "KeyJ", ctrlKey: true })).toBe(true);
      release(CONTROL, "KeyJ");
    });
  });

  describe("reserved", () => {
    // The props are computed once at load, so a desktop run needs a fresh module.
    const loadDesktopProps = async (): Promise<PTriggers.ProviderProps> => {
      mocks.engine = "tauri";
      vi.resetModules();
      try {
        return (await import("@/app/triggers")).Triggers.PROVIDER_PROPS;
      } finally {
        mocks.engine = "web";
      }
    };

    const renderHint = (props: PTriggers.ProviderProps, trigger: PTriggers.Trigger) =>
      render(
        <PTriggers.Provider {...props}>
          <PTriggers.Text trigger={trigger} />
        </PTriggers.Provider>,
      ).container;

    it("should hide the hint for a shortcut the browser keeps", () => {
      expect(renderHint(Triggers.PROVIDER_PROPS, ["Control", "T"]).textContent).toBe(
        "",
      );
    });

    it("should keep the hint for a shortcut the browser passes on", () => {
      expect(
        renderHint(Triggers.PROVIDER_PROPS, ["Control", "S"]).textContent,
      ).toContain("S");
    });

    it("should keep every hint in the desktop app", async () => {
      const props = await loadDesktopProps();
      expect(renderHint(props, ["Control", "T"]).textContent).toContain("T");
    });
  });
});
