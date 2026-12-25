// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming } from "@synnaxlabs/lyra/theming";

import { BASE_THEMES } from "@/code/language";

/** @returns the Monaco theme that colors a language in the current Lyra theme. */
export const useTheme = (hasCustomTheme: boolean): string => {
  const { dark } = Theming.use();
  if (hasCustomTheme) return dark ? BASE_THEMES.dark : BASE_THEMES.light;
  return dark ? "vs-dark" : "vs";
};

/**
 * Sets the theme of every editor and colored block. Unlike monaco.editor.setTheme, it
 * resolves once code takes the colors of the theme. Monaco must be initialized.
 */
export const applyTheme = async (name: string): Promise<void> => {
  const { ConfigurationTarget, getService, IWorkbenchThemeService } =
    await import("@codingame/monaco-vscode-api/services");
  const themes = await getService(IWorkbenchThemeService);
  const theme = (await themes.getColorThemes()).find((t) => t.settingsId === name);
  await themes.setColorTheme(theme ?? name, ConfigurationTarget.MEMORY);
};
