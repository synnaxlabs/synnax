// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";
import { createRequire } from "node:module";

import { beforeEach, describe, expect, it, vi } from "vitest";

import { Code } from "@/code";

const { registerExtensionMock, registerFileURLMock, updateMock, whenReadyMock } =
  vi.hoisted(() => ({
    registerExtensionMock: vi.fn(),
    registerFileURLMock: vi.fn(),
    updateMock: vi.fn(),
    whenReadyMock: vi.fn(async () => {}),
  }));
vi.mock("@codingame/monaco-vscode-api/extensions", () => ({
  registerExtension: registerExtensionMock,
  ExtensionHostKind: { LocalProcess: 1 },
}));
vi.mock("@codingame/monaco-vscode-extension-api", () => ({
  workspace: { getConfiguration: () => ({ update: updateMock }) },
  ConfigurationTarget: { Global: 1 },
}));

interface ThemeManifest {
  contributes: { themes: { id: string }[] };
}

const readThemeManifest = (): ThemeManifest => {
  const path = createRequire(import.meta.url).resolve(
    "@codingame/monaco-vscode-theme-defaults-default-extension/resources/package.json",
  );
  return JSON.parse(readFileSync(path, "utf-8")) as ThemeManifest;
};

const LANGUAGE: Code.Language = {
  name: "arc",
  configuration: "{}",
  grammar: { scopeName: "source.arc", raw: "{}" },
  theme: {
    semanticTokenColors: { dark: { keyword: "#fff" }, light: { keyword: "#000" } },
    textMateRules: {
      dark: [{ scope: "keyword.arc", settings: { foreground: "#fff" } }],
      light: [{ scope: "keyword.arc", settings: { foreground: "#000" } }],
    },
  },
};

describe("language", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    registerExtensionMock.mockReturnValue({
      registerFileUrl: registerFileURLMock,
      whenReady: whenReadyMock,
    });
  });

  describe("BASE_THEMES", () => {
    // VS Code renamed these ids (dropping a "Default " prefix) in the upgrade to
    // monaco-vscode-api v36. Nothing failed loudly: the base theme still resolved
    // through a compatibility shim, but the token color customizations are matched
    // literally against the theme's settings id, so every language color was dropped.
    it("should name themes the installed VS Code theme extension contributes", () => {
      const ids = readThemeManifest().contributes.themes.map(({ id }) => id);
      for (const theme of Object.values(Code.BASE_THEMES)) expect(ids).toContain(theme);
    });
  });

  describe("registerLanguage", () => {
    it("should scope the token colors to the base themes the editor selects", async () => {
      await Code.registerLanguage(LANGUAGE);
      const scopes = updateMock.mock.calls.map(([, value]) => Object.keys(value));
      expect(scopes).toEqual([
        [`[${Code.BASE_THEMES.dark}]`, `[${Code.BASE_THEMES.light}]`],
        [`[${Code.BASE_THEMES.dark}]`, `[${Code.BASE_THEMES.light}]`],
      ]);
    });

    it("should register the grammar and configuration files", async () => {
      await Code.registerLanguage(LANGUAGE);
      const paths = registerFileURLMock.mock.calls.map(([path]) => path);
      expect(paths).toEqual([
        "./arc.tmLanguage.json",
        "./arc.language-configuration.json",
      ]);
    });

    it("should register a grammar that holds characters outside Latin-1", async () => {
      const raw = JSON.stringify({ match: "[α-ω→≤]+" });
      await Code.registerLanguage({
        ...LANGUAGE,
        grammar: { scopeName: "source.arc", raw },
      });
      const [, url] = registerFileURLMock.mock.calls[0] as [string, string];
      const body = url.slice(url.indexOf(",") + 1);
      expect(decodeURIComponent(body)).toBe(raw);
    });

    it("should resolve only once Monaco has added the language", async () => {
      let ready = (): void => {};
      whenReadyMock.mockReturnValueOnce(
        new Promise<void>((resolve) => {
          ready = resolve;
        }),
      );
      let registered = false;
      const done = Code.registerLanguage(LANGUAGE).then(() => {
        registered = true;
      });
      await vi.waitFor(() => expect(whenReadyMock).toHaveBeenCalled());
      expect(registered).toBe(false);
      expect(updateMock).not.toHaveBeenCalled();
      ready();
      await done;
      expect(updateMock).toHaveBeenCalled();
    });
  });
});
