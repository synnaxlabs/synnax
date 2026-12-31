// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { existsSync } from "node:fs";
import { fileURLToPath } from "node:url";

import type {
  AstroUserConfig,
  ClientDirectiveConfig,
  InjectedRoute,
  InjectedType,
} from "astro";
import postcss from "postcss";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import { CDN } from "./cdn";
import { integration } from "./integration";

describe("integration", () => {
  const routes: InjectedRoute[] = [];
  const directives: ClientDirectiveConfig[] = [];
  const types: InjectedType[] = [];
  const configs: Pick<AstroUserConfig, "vite">[] = [];

  beforeAll(() => {
    const { hooks } = integration();
    hooks["astro:config:setup"]({
      injectRoute: (route) => routes.push(route),
      addClientDirective: (directive) => directives.push(directive),
      updateConfig: (config) => configs.push(config),
    });
    hooks["astro:config:done"]({
      injectTypes: (type) => {
        types.push(type);
        return new URL("file:///types.d.ts");
      },
    });
  });

  it("should inject the favicons, the robots.txt, and the consent route", () => {
    expect(routes.map(({ pattern }) => pattern)).toEqual([
      "/favicon.ico",
      "/favicon.svg",
      "/robots.txt",
      "/consent",
    ]);
  });

  it("should prerender every route but the consent route", () => {
    routes.forEach(({ pattern, prerender }) =>
      expect(prerender).toBe(pattern !== "/consent"),
    );
  });

  it("should point every route at an existing entry point", () => {
    routes.forEach(({ entrypoint }) =>
      expect(existsSync(fileURLToPath(entrypoint))).toBe(true),
    );
  });

  it("should add the interaction directive from an existing entry point", () => {
    expect(directives.map(({ name }) => name)).toEqual(["interaction"]);
    expect(existsSync(fileURLToPath(directives[0].entrypoint))).toBe(true);
  });

  it("should declare the interaction directive for type checks", () => {
    expect(types).toHaveLength(1);
    expect(types[0].content).toContain('"client:interaction"');
  });

  describe("Vite options", () => {
    const vite = () => configs[0].vite;

    it("should bundle Lyra and the shared components for SSR", () => {
      expect(vite()?.ssr?.noExternal).toEqual([
        "@synnaxlabs/lyra",
        "@synnaxlabs/site-common",
      ]);
    });

    it("should sort the Lyra styles into cascade layers", () => {
      const { postcss } = vite()?.css ?? {};
      expect(typeof postcss === "object" ? postcss.plugins : []).toHaveLength(1);
    });

    it("should declare the layers of the site below the Lyra layers", async () => {
      const configs: Pick<AstroUserConfig, "vite">[] = [];
      integration({
        layersBelow: [{ name: "reset", files: /reset\.css$/ }],
      }).hooks["astro:config:setup"]({
        injectRoute: () => {},
        addClientDirective: () => {},
        updateConfig: (config) => configs.push(config),
      });
      const options = configs[0].vite?.css?.postcss;
      if (typeof options !== "object") throw new Error("no PostCSS options");
      const { css } = await postcss(options.plugins).process("* { margin: 0; }", {
        from: "/site/reset.css",
      });
      expect(css).toBe(
        "@layer reset, lyra.base, lyra.components;@layer reset {* { margin: 0; } }",
      );
    });

    it("should fix the color scheme only of a site that names one", () => {
      expect(vite()?.define).toEqual({});
      const fixed: Pick<AstroUserConfig, "vite">[] = [];
      integration({ scheme: "dark" }).hooks["astro:config:setup"]({
        injectRoute: () => {},
        addClientDirective: () => {},
        updateConfig: (config) => fixed.push(config),
      });
      expect(fixed[0].vite?.define).toEqual({
        "import.meta.env.COLOR_SCHEME": '"dark"',
      });
      const { postcss } = fixed[0].vite?.css ?? {};
      expect(typeof postcss === "object" ? postcss.plugins : []).toHaveLength(2);
    });

    it("should never inline a font", () => {
      const limit = vite()?.build?.assetsInlineLimit;
      if (typeof limit !== "function") throw new Error("no inline limit function");
      expect(limit("inter.woff2", Buffer.from(""))).toBe(false);
      expect(limit("inter.woff", Buffer.from(""))).toBe(false);
      expect(limit("logo.svg", Buffer.from(""))).toBeUndefined();
    });
  });

  describe("image downloads", () => {
    afterEach(() => {
      vi.useRealTimers();
      vi.unstubAllGlobals();
    });

    it("should retry a lost download until the build has its images", async () => {
      vi.useFakeTimers();
      const fetcher = vi
        .fn<typeof fetch>()
        .mockRejectedValueOnce(new TypeError("fetch failed"))
        .mockResolvedValueOnce(new Response("image"));
      vi.stubGlobal("fetch", fetcher);
      const warn = vi.fn();
      const { hooks } = integration();
      hooks["astro:build:start"]({ logger: { warn } });
      const response = globalThis.fetch(`${CDN}/a.png`);
      await vi.runAllTimersAsync();
      expect(await (await response).text()).toBe("image");
      expect(warn).toHaveBeenCalledOnce();
      hooks["astro:build:generated"]();
      expect(globalThis.fetch).toBe(fetcher);
    });
  });
});
