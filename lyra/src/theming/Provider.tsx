// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, record, strings, zod } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { flushSync } from "react-dom";

import { context } from "@/context";
import { CSS } from "@/css";
import { theme as baseTheme } from "@/theme";
import { toCSSVars } from "@/theming/css";

export interface ContextValue {
  theme: baseTheme.Theme;
  toggleTheme: () => void;
  setTheme: (key: string) => void;
}

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: {
    theme: zod.parse(baseTheme.themeZ, baseTheme.SYNNAX_THEMES.synnaxLight, {
      label: "theme",
    }),
    toggleTheme: () => {},
    setTheme: () => {},
  },
  displayName: "Theming.Context",
});
export { useContext };

export interface UseProviderProps {
  theme?: deep.Partial<baseTheme.ThemeSpec> & { key: string };
  setTheme?: (key: string) => void;
  toggleTheme?: () => void;
  themes?: Record<string, baseTheme.ThemeSpec>;
  lightTheme?: string;
  darkTheme?: string;
}

const prefersDark = () =>
  typeof window?.matchMedia === "undefined"
    ? null
    : window.matchMedia("(prefers-color-scheme: dark)");

const isDarkMode = (): boolean => prefersDark()?.matches ?? true;

const OVERRIDDEN_KEYS = ["synnaxLight", "synnaxDark"];

/** @returns the variant the caller's theme pins, or null when it names none. */
const pinnedKey = (theme: UseProviderProps["theme"]): string | null =>
  theme != null && OVERRIDDEN_KEYS.includes(theme.key) ? theme.key : null;

const parseThemes = (
  theme: UseProviderProps["theme"],
  themes: Record<string, baseTheme.ThemeSpec>,
): Record<string, baseTheme.Theme> => {
  if (theme != null) {
    // The override applies to both variants, and each keeps its own key and mode. The
    // caller's key pins a variant when it names one and is otherwise ignored.
    const { key: _, dark: __, ...override } = theme;
    const synnaxLight = zod.parse(
      baseTheme.themeZ,
      deep.override(baseTheme.SYNNAX_LIGHT, override),
      { label: "theme" },
    );
    const synnaxDark = zod.parse(
      baseTheme.themeZ,
      deep.override(baseTheme.SYNNAX_DARK, override),
      { label: "theme" },
    );
    return { synnaxLight, synnaxDark };
  }
  return record.map(themes, (value) =>
    zod.parse(baseTheme.themeZ, value, { label: "theme" }),
  );
};

/**
 * Holds the selected theme and the functions that change it, for {@link Provider}.
 *
 * @throws {Error} if `themes` has no theme for the selected key, such as an unknown
 * `lightTheme`, `darkTheme`, or key given to `setTheme`.
 */
export const useProvider = ({
  theme,
  themes = baseTheme.SYNNAX_THEMES,
  setTheme,
  toggleTheme,
  lightTheme = "synnaxLight",
  darkTheme = "synnaxDark",
}: UseProviderProps): ContextValue => {
  const [selected, setSelected] = useState<string>(
    () => pinnedKey(theme) ?? (isDarkMode() ? darkTheme : lightTheme),
  );
  const [prevTheme, setPrevTheme] = useState(theme);
  if (theme !== prevTheme) {
    setPrevTheme(theme);
    const pinned = pinnedKey(theme);
    if (pinned != null) setSelected(pinned);
  }

  const parsedThemes = parseThemes(theme, themes);

  const handleToggle = (): void => {
    const keys = Object.keys(themes);
    const index = keys.indexOf(selected);
    const next = keys[(index + 1) % keys.length];
    if (next != null) setSelected(next);
  };

  const parsedTheme = parsedThemes[selected];

  // When a caller supplies theme, they own OS-sync (or the decision to opt out of
  // it) themselves; listening here too would flip selected out from under a
  // caller that has deliberately pinned the theme.
  useEffect(() => {
    if (theme != null) return;
    const listener = (): void => setSelected(isDarkMode() ? darkTheme : lightTheme);
    const query = prefersDark();
    query?.addEventListener("change", listener);
    return () => query?.removeEventListener("change", listener);
  }, [theme]);

  if (parsedTheme == null) throw new Error(`no theme has the key "${selected}"`);
  return {
    theme: parsedTheme,
    toggleTheme: toggleTheme ?? handleToggle,
    setTheme: setTheme ?? setSelected,
  };
};

export const use = (): baseTheme.Theme => useContext().theme;

export interface ProviderProps extends PropsWithChildren<unknown>, UseProviderProps {
  applyCSSVars?: boolean;
  defaultTheme?: string;
  el?: HTMLElement | null;
}

const CLASS_PREFIX = "lyra-theme-";

const setThemeClass = (el: HTMLElement, theme: baseTheme.Theme): void => {
  const existing = Array.from(el.classList).find((c) => c.startsWith(CLASS_PREFIX));
  if (existing != null) el.classList.remove(existing);
  el.classList.add(`${CLASS_PREFIX}${strings.toKebab(theme.key)}`);
};

// Colors that ease into the new theme would trail the crossfade.
const finishTransitions = (): void =>
  document.getAnimations().forEach((animation) => {
    if (animation instanceof CSSTransition) animation.finish();
  });

/**
 * Provides the theme and applies its CSS variables to el, or to the document root when
 * el is undefined. A theme change on the document root crossfades the whole page, or
 * switches at once where view transitions are missing.
 */
export const Provider = ({
  children,
  applyCSSVars = true,
  el,
  ...rest
}: ProviderProps): ReactElement => {
  const ret = useProvider(rest);
  const [shown, setShown] = useState(ret.theme);
  const theme = shown.key === ret.theme.key ? ret.theme : shown;

  // A transition's callback applies the latest theme, even if the key changed again.
  const latest = useRef(ret.theme);
  useLayoutEffect(() => {
    latest.current = ret.theme;
    if (shown.key === ret.theme.key) return;
    if (el !== undefined || !("startViewTransition" in document)) {
      setShown(ret.theme);
      return;
    }
    document.startViewTransition(() => {
      flushSync(() => setShown(latest.current));
      finishTransitions();
    });
  }, [ret.theme.key]);

  // The theme.key dep will not trigger a re-render if the theme properties change but
  // not the key. This reduces re-renders, but should be corrected once the user has the
  // ability to edit the theme themselves.
  useLayoutEffect(() => {
    const target = el === undefined ? document.documentElement : el;
    if (target == null) return;
    setThemeClass(target, theme);
    if (applyCSSVars) CSS.applyVars(target, toCSSVars(theme));
    else CSS.removeVars(target, "--pluto");
  }, [theme.key, el]);

  return <Context value={{ ...ret, theme }}>{children}</Context>;
};
