// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Theming } from "@/theming";

const renderTheming = (theme?: Theming.ProviderProps["theme"]) =>
  renderHook(() => Theming.useContext(), {
    wrapper: ({ children }: PropsWithChildren): ReactElement => (
      <Theming.Provider theme={theme}>{children}</Theming.Provider>
    ),
  });

describe("Theming", () => {
  beforeEach(() => {
    vi.stubGlobal("matchMedia", undefined);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("should provide the dark theme where matchMedia is missing", () => {
    const { result } = renderTheming();
    expect(result.current.theme.name).toBe("Synnax Dark");
  });

  it("should toggle a theme", () => {
    const { result } = renderTheming();
    expect(result.current.theme.name).toBe("Synnax Dark");
    act(() => result.current.toggleTheme());
    expect(result.current.theme.name).toBe("Synnax Light");
  });

  it("should switch the theme at once where view transitions are missing", () => {
    expect("startViewTransition" in document).toBe(false);
    const { result } = renderTheming();
    act(() => result.current.toggleTheme());
    expect(document.documentElement.classList).toContain("lyra-theme-synnax-light");
  });

  it("should apply an override to both variants and keep their keys", () => {
    const { result } = renderTheming({
      key: "my-theme",
      colors: { primary: "#be9223" },
    });
    expect(result.current.theme.key).toBe("synnaxDark");
    expect(result.current.theme.name).toBe("Synnax Dark");
    expect(result.current.theme.colors.primary.z).toEqual(color.construct("#be9223"));
    act(() => result.current.toggleTheme());
    expect(result.current.theme.key).toBe("synnaxLight");
    expect(result.current.theme.name).toBe("Synnax Light");
    expect(result.current.theme.colors.primary.z).toEqual(color.construct("#be9223"));
  });

  it("should take each status text color from its own palette ramp", () => {
    const { result } = renderTheming();
    const expectFromRamps = () => {
      const { colors } = result.current.theme;
      const pairs = [
        [colors.primaryText, colors.primary],
        [colors.errorText, colors.error],
        [colors.warningText, colors.warning],
      ] as const;
      for (const [text, ramp] of pairs)
        expect(Object.values(ramp).map((step) => color.hex(step))).toContain(
          color.hex(text),
        );
    };
    expectFromRamps();
    act(() => result.current.toggleTheme());
    expect(result.current.theme.name).toBe("Synnax Light");
    expectFromRamps();
  });

  it("should switch to the variant a new theme prop pins", () => {
    let theme: Theming.ProviderProps["theme"] = { key: "synnaxDark" };
    const { result, rerender } = renderHook(() => Theming.useContext(), {
      wrapper: ({ children }: PropsWithChildren): ReactElement => (
        <Theming.Provider theme={theme}>{children}</Theming.Provider>
      ),
    });
    expect(result.current.theme.key).toBe("synnaxDark");
    theme = { key: "synnaxLight" };
    rerender();
    expect(result.current.theme.key).toBe("synnaxLight");
  });

  it("should throw when no theme has the selected key", () => {
    const renderMissing = () =>
      renderHook(() => Theming.useProvider({ darkTheme: "missing" }));
    expect(renderMissing).toThrow('no theme has the key "missing"');
  });

  describe("OS color-scheme sync", () => {
    let matches = false;
    let listener: ((e: MediaQueryListEvent) => void) | null = null;
    const mql = {
      get matches() {
        return matches;
      },
      addEventListener: (_: string, cb: (e: MediaQueryListEvent) => void) => {
        listener = cb;
      },
      removeEventListener: () => {
        listener = null;
      },
    } as unknown as MediaQueryList;
    const fireOSChange = (next: boolean): void => {
      matches = next;
      listener?.({ matches: next } as MediaQueryListEvent);
    };

    afterEach(() => {
      matches = false;
      listener = null;
    });

    it("follows OS changes when no theme prop is supplied", () => {
      vi.stubGlobal("matchMedia", vi.fn().mockReturnValue(mql));
      const { result } = renderTheming();
      expect(result.current.theme.name).toBe("Synnax Light");
      act(() => fireOSChange(true));
      expect(result.current.theme.name).toBe("Synnax Dark");
    });

    it("ignores OS changes once a caller pins an explicit theme", () => {
      vi.stubGlobal("matchMedia", vi.fn().mockReturnValue(mql));
      const { result } = renderTheming({ key: "synnaxLight" });
      expect(result.current.theme.name).toBe("Synnax Light");
      act(() => fireOSChange(true));
      expect(result.current.theme.name).toBe("Synnax Light");
    });
  });

  describe("OS listener with a new media query list per call", () => {
    let matches = false;
    const listeners = new Set<(e: MediaQueryListEvent) => void>();
    const matchMedia = (): MediaQueryList => {
      const own = new Set<(e: MediaQueryListEvent) => void>();
      return {
        get matches() {
          return matches;
        },
        addEventListener: (_: string, l: (e: MediaQueryListEvent) => void) => {
          own.add(l);
          listeners.add(l);
        },
        removeEventListener: (_: string, l: (e: MediaQueryListEvent) => void) => {
          if (!own.has(l)) return;
          own.delete(l);
          listeners.delete(l);
        },
      } as unknown as MediaQueryList;
    };
    const fireOSChange = (next: boolean): void => {
      matches = next;
      for (const l of listeners) l({ matches: next } as MediaQueryListEvent);
    };

    afterEach(() => {
      matches = false;
      listeners.clear();
    });

    it("should remove its OS listener on unmount", () => {
      vi.stubGlobal("matchMedia", vi.fn(matchMedia));
      const { unmount } = renderTheming();
      unmount();
      expect(listeners.size).toBe(0);
    });

    it("should stop following the OS once a caller pins a theme", () => {
      vi.stubGlobal("matchMedia", vi.fn(matchMedia));
      const props: Pick<Theming.ProviderProps, "theme"> = {};
      const { result, rerender } = renderHook(() => Theming.useContext(), {
        wrapper: ({ children }: PropsWithChildren): ReactElement => (
          <Theming.Provider theme={props.theme}>{children}</Theming.Provider>
        ),
      });
      props.theme = { key: "synnaxLight" };
      rerender();
      expect(result.current.theme.name).toBe("Synnax Light");
      act(() => fireOSChange(true));
      expect(result.current.theme.name).toBe("Synnax Light");
    });
  });
});
