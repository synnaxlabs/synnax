// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EventEmitter } from "node:events";
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { env } from "@/env";
import { ValidationError } from "@/index";

const ENV = {
  SYNNAX_CLIENT_HOST: "core.env",
  SYNNAX_CLIENT_PORT: "9091",
  SYNNAX_CLIENT_API_KEY: "syk_env",
  SYNNAX_CLIENT_INSECURE: "false",
};

const CODE = {
  provider: "idp",
  code: "code",
  verifier: "verifier",
  redirectUri: "http://127.0.0.1:4242/callback",
};

const throwing = (error: Error): env.Env =>
  new Proxy(
    {},
    {
      get: () => {
        throw error;
      },
    },
  );

const notCapable = (): Error => {
  const error = new Error("Requires env access");
  error.name = "NotCapable";
  return error;
};

describe("resolveParams", () => {
  it.each<[string, env.Given, env.Env, env.Given]>([
    [
      "the variables fill every missing field",
      {},
      ENV,
      { host: "core.env", port: 9091, apiKey: "syk_env", insecure: false },
    ],
    [
      "the params win over the variables",
      { host: "core.given", port: 80, apiKey: "syk_given", insecure: true },
      ENV,
      { host: "core.given", port: 80, apiKey: "syk_given", insecure: true },
    ],
    [
      "a variable fills a field the params leave out",
      { host: "rig", port: 9090 },
      ENV,
      { host: "rig", port: 9090, apiKey: "syk_env", insecure: false },
    ],
    [
      "the defaults fill last",
      {},
      { SYNNAX_CLIENT_HOST: "core.env" },
      { host: "core.env", port: 9090, apiKey: undefined, insecure: false },
    ],
    [
      "an empty host is unset",
      { host: "" },
      { SYNNAX_CLIENT_HOST: "core.env" },
      { host: "core.env", port: 9090, apiKey: undefined, insecure: false },
    ],
    [
      "values are trimmed, and an empty value is unset",
      {},
      {
        SYNNAX_CLIENT_HOST: " core.env\n",
        SYNNAX_CLIENT_PORT: "",
        SYNNAX_CLIENT_API_KEY: "syk_env\n",
        SYNNAX_CLIENT_INSECURE: " ",
      },
      { host: "core.env", port: 9090, apiKey: "syk_env", insecure: false },
    ],
    [
      "credentials in the params keep SYNNAX_CLIENT_API_KEY out",
      { username: "u", password: "p" },
      ENV,
      {
        host: "core.env",
        port: 9091,
        username: "u",
        password: "p",
        apiKey: undefined,
        insecure: false,
      },
    ],
    [
      "a token in the params keeps SYNNAX_CLIENT_API_KEY out",
      { host: "rig", token: "t" },
      ENV,
      { host: "rig", port: 9091, token: "t", apiKey: undefined, insecure: false },
    ],
    [
      "an OpenID Connect code in the params keeps SYNNAX_CLIENT_API_KEY out",
      { host: "rig", oidc: CODE },
      ENV,
      { host: "rig", port: 9091, oidc: CODE, apiKey: undefined, insecure: false },
    ],
    [
      "a variable that Deno cannot read is unset",
      { host: "rig" },
      throwing(notCapable()),
      { host: "rig", port: 9090, apiKey: undefined, insecure: false },
    ],
  ])("should resolve when %s", (_, params, vars, expected) => {
    expect(env.resolveParams(params, vars)).toEqual(expected);
  });

  it.each([
    ["1", true],
    ["yes", true],
    ["TRUE", true],
    ["0", false],
    ["no", false],
    ["false", false],
  ])("should read SYNNAX_CLIENT_INSECURE=%j as %s", (value, insecure) => {
    const vars = { SYNNAX_CLIENT_INSECURE: value };
    expect(env.resolveParams({ host: "rig" }, vars).insecure).toEqual(insecure);
  });

  it.each<[env.Given, env.Env, boolean]>([
    [{ caCert: "pem" }, {}, false],
    [{ caCert: "pem" }, { SYNNAX_CLIENT_INSECURE: "true" }, false],
    [{ caCert: "pem", insecure: true }, { SYNNAX_CLIENT_INSECURE: "false" }, true],
    [{ insecure: true }, { SYNNAX_CLIENT_INSECURE: "false" }, true],
  ])("should take insecure and the CA from %j over %j", (params, vars, insecure) => {
    expect(env.resolveParams({ host: "rig", ...params }, vars).insecure).toEqual(
      insecure,
    );
  });

  it.each<[string, env.Given, env.Env, boolean]>([
    ["secure false", { secure: false }, {}, true],
    ["secure true", { secure: true }, {}, false],
    ["SYNNAX_SECURE false", {}, { SYNNAX_SECURE: "false" }, true],
    ["SYNNAX_SECURE true", {}, { SYNNAX_SECURE: "true" }, false],
  ])("should read the deprecated %s with a warning", (_, params, vars, insecure) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const resolved = env.resolveParams({ host: "rig", ...params }, vars);
    expect(resolved.insecure).toBe(insecure);
    expect(resolved).not.toHaveProperty("secure");
    expect(warn).toHaveBeenCalledOnce();
    expect(warn.mock.calls[0][0]).toContain("deprecated and goes in 0.64");
    warn.mockRestore();
  });

  describe("deprecated variable names", () => {
    const resolve = (vars: env.Env) =>
      env.resolveParams({ username: "u", password: "p" }, vars);

    it.each<[string, env.Env, Partial<ReturnType<typeof resolve>>]>([
      ["SYNNAX_HOST", { SYNNAX_HOST: "old" }, { host: "old" }],
      ["SYNNAX_PORT", { SYNNAX_CLIENT_HOST: "h", SYNNAX_PORT: "9092" }, { port: 9092 }],
    ])("should read %s alone with a warning", (name, vars, expected) => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      expect(resolve(vars)).toMatchObject(expected);
      expect(warn).toHaveBeenCalledExactlyOnceWith(
        `${name} is deprecated and goes in 0.64. Use SYNNAX_CLIENT_${name.slice(7)}.`,
      );
      warn.mockRestore();
    });

    it("should read SYNNAX_API_KEY alone with a warning", () => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const vars = { SYNNAX_CLIENT_HOST: "h", SYNNAX_API_KEY: "syk_old" };
      expect(env.resolveParams({}, vars).apiKey).toBe("syk_old");
      expect(warn).toHaveBeenCalledOnce();
      warn.mockRestore();
    });

    it.each<[string, env.Env, Partial<ReturnType<typeof resolve>>]>([
      [
        "SYNNAX_HOST",
        { SYNNAX_CLIENT_HOST: "new", SYNNAX_HOST: "old" },
        { host: "new" },
      ],
      [
        "SYNNAX_PORT",
        { SYNNAX_CLIENT_HOST: "h", SYNNAX_CLIENT_PORT: "9093", SYNNAX_PORT: "9092" },
        { port: 9093 },
      ],
      [
        "SYNNAX_PORT that is not valid",
        { SYNNAX_CLIENT_HOST: "h", SYNNAX_CLIENT_PORT: "9093", SYNNAX_PORT: "abc" },
        { port: 9093 },
      ],
    ])("should ignore %s when its new name is set", (_, vars, expected) => {
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      expect(resolve(vars)).toMatchObject(expected);
      expect(warn).not.toHaveBeenCalled();
      warn.mockRestore();
    });
  });

  it.each<[string, env.Given, env.Env, boolean]>([
    [
      "secure next to an agreeing insecure",
      { insecure: true, secure: false },
      {},
      true,
    ],
    [
      "SYNNAX_CLIENT_INSECURE next to an agreeing SYNNAX_SECURE",
      {},
      { SYNNAX_CLIENT_INSECURE: "false", SYNNAX_SECURE: "true" },
      false,
    ],
    [
      "SYNNAX_CLIENT_INSECURE over a disagreeing SYNNAX_SECURE",
      {},
      { SYNNAX_CLIENT_INSECURE: "true", SYNNAX_SECURE: "true" },
      true,
    ],
    [
      "SYNNAX_CLIENT_INSECURE over a SYNNAX_SECURE that is not valid",
      {},
      { SYNNAX_CLIENT_INSECURE: "false", SYNNAX_SECURE: "maybe" },
      false,
    ],
  ])("should read %s with no warning", (_, params, vars, insecure) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const resolved = env.resolveParams({ host: "rig", ...params }, vars);
    expect(resolved.insecure).toBe(insecure);
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });

  it("should reject insecure and secure options that disagree", () => {
    const params = { host: "rig", insecure: true, secure: true };
    expect(() => env.resolveParams(params)).toThrow(ValidationError);
    expect(() => env.resolveParams(params)).toThrow("insecure and secure disagree");
  });

  it("should read no variable for a field the params give", () => {
    const params = { host: "rig", port: 80, apiKey: "k", insecure: true };
    expect(env.resolveParams(params, throwing(new Error("read")))).toEqual(params);
  });

  it("should not name a variable when no variables or system are given", () => {
    expect(() => env.resolveParams({})).toThrow(/^give a host$/);
  });

  it.each<[env.Given, env.Env, string]>([
    [{}, {}, "give a host, or set SYNNAX_CLIENT_HOST"],
    [
      { apiKey: "k" },
      { SYNNAX_CLIENT_HOST: " " },
      "give a host, or set SYNNAX_CLIENT_HOST",
    ],
    [
      { host: "rig" },
      { SYNNAX_CLIENT_PORT: "abc" },
      "SYNNAX_CLIENT_PORT must be a port",
    ],
    [{ host: "rig" }, { SYNNAX_CLIENT_PORT: "0" }, "SYNNAX_CLIENT_PORT must be a port"],
    [
      { host: "rig" },
      { SYNNAX_CLIENT_PORT: "65536" },
      "SYNNAX_CLIENT_PORT must be a port",
    ],
    [
      { host: "rig" },
      { SYNNAX_CLIENT_INSECURE: "maybe" },
      "SYNNAX_CLIENT_INSECURE must be true or",
    ],
  ])("should reject %j with %j", (params, vars, message) => {
    expect(() => env.resolveParams(params, vars)).toThrow(ValidationError);
    expect(() => env.resolveParams(params, vars)).toThrow(message);
  });

  it("should reject a runtime with no environment variables and no host", () => {
    expect(() => env.resolveParams({}, undefined)).toThrow(ValidationError);
  });

  it("should let errors other than NotCapable propagate", () => {
    expect(() => env.resolveParams({}, throwing(new Error("read")))).toThrow("read");
  });
});

const DESKTOP_FILE = {
  host: "localhost",
  port: 9095,
  insecure: false,
  api_key_helper: "/app/synnax-desktop-key",
};

const desktop = (
  file: object | null = DESKTOP_FILE,
  run: env.Run | null = { status: 0, stdout: "syk_desktop\n", stderr: "" },
): env.System => ({
  platform: "linux",
  modified: () => 0,
  readFile: () => (file == null ? null : JSON.stringify(file)),
  run: vi.fn(async () => run),
});

describe("resolveInsecure", () => {
  it.each([
    [{ secure: false }, true],
    [{ secure: true }, false],
  ])("should give the inverse of %j with no warning when warn is false", (p, want) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    expect(env.resolveInsecure(p, { warn: false })).toBe(want);
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });

  it("should warn for the deprecated secure by default", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    expect(env.resolveInsecure({ secure: false })).toBe(true);
    expect(warn).toHaveBeenCalledOnce();
    warn.mockRestore();
  });

  it("should reject values that disagree when warn is false", () => {
    expect(() =>
      env.resolveInsecure({ insecure: true, secure: true }, { warn: false }),
    ).toThrow("insecure and secure disagree");
  });

  it("should reject insecure true with a TLS proxy", () => {
    expect(() =>
      env.resolveInsecure({ insecure: true, tlsProxy: "http://127.0.0.1:5000" }),
    ).toThrow("tlsProxy requires TLS");
  });

  it("should allow insecure false with a TLS proxy", () => {
    expect(
      env.resolveInsecure({ insecure: false, tlsProxy: "http://127.0.0.1:5000" }),
    ).toBe(false);
  });
});

describe("resolveParams with Synnax Desktop", () => {
  it("should fill every missing field from Synnax Desktop", async () => {
    const system = desktop();
    const resolved = env.resolveParams({}, {}, system);
    expect(resolved).toEqual({
      host: "localhost",
      port: 9095,
      loadAPIKey: expect.any(Function),
      insecure: false,
    });
    expect(await resolved.loadAPIKey?.()).toEqual("syk_desktop");
    expect(system.run).toHaveBeenCalledWith("/app/synnax-desktop-key", undefined);
  });

  it.each([
    [false, true],
    [true, false],
  ])("should read secure %s from an older Synnax Desktop file", (secure, insecure) => {
    const { insecure: _, ...file } = DESKTOP_FILE;
    const system = desktop({ ...file, secure });
    expect(env.resolveParams({}, {}, system).insecure).toBe(insecure);
  });

  it("should reject a Synnax Desktop file with neither insecure nor secure", () => {
    const { insecure: _, ...file } = DESKTOP_FILE;
    expect(() => env.resolveParams({}, {}, desktop(file))).toThrow(
      "Cannot read ~/.config/synnax/desktop.json",
    );
  });

  it("should not run the key helper until the key is loaded", () => {
    const system = desktop();
    env.resolveParams({}, {}, system);
    expect(system.run).not.toHaveBeenCalled();
  });

  it("should let the params and variables win over Synnax Desktop", () => {
    const system = desktop();
    const vars = { SYNNAX_CLIENT_INSECURE: "true", SYNNAX_CLIENT_API_KEY: "syk_env" };
    expect(env.resolveParams({ port: 80 }, vars, system)).toEqual({
      host: "localhost",
      port: 80,
      apiKey: "syk_env",
      insecure: true,
    });
    expect(system.run).not.toHaveBeenCalled();
  });

  it("should take insecure from caCert over Synnax Desktop", () => {
    const system = desktop({ ...DESKTOP_FILE, insecure: true });
    expect(env.resolveParams({ caCert: "pem" }, {}, system)).toMatchObject({
      host: "localhost",
      port: 9095,
      caCert: "pem",
      insecure: false,
    });
  });

  it("should not run the key helper when the params give credentials", () => {
    const system = desktop();
    const params = { username: "u", password: "p" };
    const resolved = env.resolveParams(params, {}, system);
    expect(resolved.apiKey).toBeUndefined();
    expect(resolved.loadAPIKey).toBeUndefined();
  });

  it("should not read Synnax Desktop when the params give a host", () => {
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: () => {
        throw new Error("read");
      },
      run: async () => {
        throw new Error("run");
      },
    };
    expect(env.resolveParams({ host: "rig" }, {}, system).host).toEqual("rig");
  });

  const thrown = (system: env.System): unknown => {
    try {
      env.resolveParams({}, {}, system);
    } catch (e) {
      return e;
    }
    throw new Error("resolveParams did not throw");
  };

  const rejected = async (system: env.System): Promise<unknown> => {
    try {
      await env.resolveParams({}, {}, system).loadAPIKey?.();
    } catch (e) {
      return e;
    }
    throw new Error("loadAPIKey did not reject");
  };

  const reading = (error: Error): env.System => ({
    platform: "linux",
    modified: () => 0,
    readFile: () => {
      throw error;
    },
    run: async () => null,
  });

  it("should not name Synnax Desktop when there is no file", () => {
    const error = thrown(desktop(null));
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty("message", "give a host, or set SYNNAX_CLIENT_HOST");
  });

  it("should name the Deno permission that hid Synnax Desktop", () => {
    const cause = notCapable();
    const error = thrown(reading(cause));
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      "give a host, or set SYNNAX_CLIENT_HOST. Deno has no permission to look for " +
        "Synnax Desktop: Requires env access",
    );
    expect(error).toHaveProperty("cause", cause);
  });

  it("should name each file when none can be read", () => {
    const cause = new Error("EACCES: permission denied");
    const error = thrown(reading(cause));
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      "Cannot read ~/.config/synnax/desktop.json: EACCES: permission denied. " +
        "Cannot read ~/.synnax/desktop.json: EACCES: permission denied",
    );
    expect(error).toHaveProperty("cause", cause);
  });

  it("should name Synnax Desktop when Deno cannot run the key helper", async () => {
    const cause = notCapable();
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: () => JSON.stringify(DESKTOP_FILE),
      run: async () => {
        throw cause;
      },
    };
    const error = await rejected(system);
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      "Cannot run the key helper of Synnax Desktop: Requires env access",
    );
    expect(error).toHaveProperty("cause", cause);
  });

  it("should reject when Synnax Desktop is not running", async () => {
    const error = await rejected(desktop(DESKTOP_FILE, null));
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      "Synnax Desktop is not running. Open it and try again. To connect to another " +
        "Core, give a host and a port.",
    );
  });

  it.each<[string, env.System, string]>([
    [
      "an older Synnax Desktop saved the key in the file",
      desktop({ ...DESKTOP_FILE, api_key: "syk_old" }),
      "Synnax Desktop saved its API key in an older format",
    ],
    [
      "the file has no key helper",
      desktop({ host: "localhost", port: 9095, insecure: true }),
      "Cannot read ~/.config/synnax/desktop.json. Update Synnax Desktop and open it.",
    ],
    [
      "the file is not valid JSON",
      {
        platform: "linux",
        modified: () => 0,
        readFile: () => "{",
        run: async () => null,
      },
      "Cannot read ~/.config/synnax/desktop.json",
    ],
  ])("should reject when %s", (_, system, message) => {
    expect(() => env.resolveParams({}, {}, system)).toThrow(ValidationError);
    expect(() => env.resolveParams({}, {}, system)).toThrow(message);
  });

  it("should reject the key when the key helper fails", async () => {
    const system = desktop(DESKTOP_FILE, {
      status: 1,
      stdout: "",
      stderr: "failed to read the Synnax Desktop API key: no keychain\n",
    });
    const error = await rejected(system);
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      "failed to read the Synnax Desktop API key: no keychain",
    );
  });

  describe.skipIf(process.platform === "win32")("with a real key helper", () => {
    const withDir = async (
      f: (dir: string, system: env.System) => Promise<void>,
      helperTimeout?: TimeSpan,
    ): Promise<void> => {
      const dir = mkdtempSync(join(tmpdir(), "synnax-desktop-"));
      try {
        const system = env.nodeSystem(helperTimeout);
        if (system == null) throw new Error("no system");
        await f(dir, system);
      } finally {
        rmSync(dir, { recursive: true });
      }
    };

    const writeHelper = (
      dir: string,
      mode: number,
      script = "echo syk_real",
    ): string => {
      const helper = join(dir, "synnax-desktop-key");
      writeFileSync(helper, `#!/bin/sh\n${script}\n`);
      chmodSync(helper, mode);
      return helper;
    };

    it("should read the key from the helper", async () =>
      await withDir(async (dir, real) => {
        const helper = writeHelper(dir, 0o755);
        const system: env.System = {
          platform: "linux",
          modified: () => 0,
          readFile: () => JSON.stringify({ ...DESKTOP_FILE, api_key_helper: helper }),
          run: real.run,
        };
        expect(await env.resolveParams({}, {}, system).loadAPIKey?.()).toEqual(
          "syk_real",
        );
      }));

    it("should resolve null for a helper that is not there", async () =>
      await withDir(async (dir, real) => {
        expect(await real.run(join(dir, "missing"))).toBeNull();
      }));

    it("should stop the helper when the signal aborts", async () =>
      await withDir(async (dir, real) => {
        const helper = writeHelper(dir, 0o755, "sleep 10");
        const controller = new AbortController();
        const run = real.run(helper, controller.signal);
        const start = performance.now();
        controller.abort();
        await expect(run).rejects.toThrow(
          new Error(`Stopped the key helper of Synnax Desktop at ${helper}`),
        );
        expect(performance.now() - start).toBeLessThan(1000);
      }));

    it("should name the timeout of a helper that runs too long", async () =>
      await withDir(async (dir, real) => {
        const helper = writeHelper(dir, 0o755, "sleep 10");
        await expect(real.run(helper)).rejects.toThrow(
          `The key helper of Synnax Desktop at ${helper} did not finish in`,
        );
      }, TimeSpan.milliseconds(100)));

    it("should name a helper that exists but cannot start", async () =>
      await withDir(async (dir, real) => {
        const helper = writeHelper(dir, 0o644);
        const run = real.run(helper);
        await expect(run).rejects.toThrow(ValidationError);
        await expect(run).rejects.toThrow(
          `Cannot run the key helper of Synnax Desktop at ${helper}`,
        );
      }));
  });
});

describe("resolveParams finding the file of Synnax Desktop", () => {
  const at = (platform: string, files: Record<string, object>): env.System => ({
    platform,
    modified: () => 0,
    readFile: (path) => (path in files ? JSON.stringify(files[path]) : null),
    run: async () => null,
  });

  it.each<[string, env.Env, string]>([
    ["linux", {}, "~/.config/synnax/desktop.json"],
    ["linux", { XDG_CONFIG_HOME: "/xdg" }, "/xdg/synnax/desktop.json"],
    ["linux", { XDG_CONFIG_HOME: "xdg" }, "~/.config/synnax/desktop.json"],
    ["freebsd", {}, "~/.config/synnax/desktop.json"],
    [
      "darwin",
      { XDG_CONFIG_HOME: "/xdg" },
      "~/Library/Application Support/Synnax/desktop.json",
    ],
    ["win32", {}, "~\\AppData\\Local\\Synnax\\desktop.json"],
    ["win32", { LOCALAPPDATA: "D:\\Local" }, "D:\\Local\\Synnax\\desktop.json"],
    ["win32", { LOCALAPPDATA: "Local" }, "~\\AppData\\Local\\Synnax\\desktop.json"],
    ["win32", { APPDATA: "D:\\Roaming" }, "~\\AppData\\Local\\Synnax\\desktop.json"],
    ["linux", {}, "~/.synnax/desktop.json"],
    ["darwin", {}, "~/.synnax/desktop.json"],
    ["win32", {}, "~\\.synnax\\desktop.json"],
  ])("should read the file on %s with %j at %s", (platform, vars, path) => {
    const system = at(platform, { [path]: DESKTOP_FILE });
    expect(env.resolveParams({}, vars, system).port).toEqual(9095);
  });

  it("should prefer the config directory over ~/.synnax", () => {
    const system = at("linux", {
      "~/.config/synnax/desktop.json": DESKTOP_FILE,
      "~/.synnax/desktop.json": { ...DESKTOP_FILE, port: 1 },
    });
    expect(env.resolveParams({}, {}, system).port).toEqual(9095);
  });

  it.each<[string, number, number, number]>([
    ["the newer file in ~/.synnax", 1, 2, 1],
    ["the newer file in the config directory", 2, 1, 9095],
    ["the config directory on a tie", 1, 1, 9095],
  ])("should read %s", (_, current, legacy, port) => {
    const times: Record<string, number> = {
      "~/.config/synnax/desktop.json": current,
      "~/.synnax/desktop.json": legacy,
    };
    const system: env.System = {
      ...at("linux", {
        "~/.config/synnax/desktop.json": DESKTOP_FILE,
        "~/.synnax/desktop.json": { ...DESKTOP_FILE, port: 1 },
      }),
      modified: (path) => times[path],
    };
    expect(env.resolveParams({}, {}, system).port).toEqual(port);
  });

  it.each([
    ["Deno cannot read the config directory", notCapable()],
    ["the config directory cannot be read", new Error("EACCES: permission denied")],
  ])("should read ~/.synnax when %s", (_, error) => {
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: (path) => {
        if (path === "~/.synnax/desktop.json") return JSON.stringify(DESKTOP_FILE);
        throw error;
      },
      run: async () => null,
    };
    expect(env.resolveParams({}, {}, system).port).toEqual(9095);
  });

  it("should name only the file that cannot be read when the other is missing", () => {
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: (path) => {
        if (path === "~/.synnax/desktop.json") return null;
        throw new Error("ENOTDIR: not a directory");
      },
      run: async () => null,
    };
    expect(() => env.resolveParams({}, {}, system)).toThrow(
      new ValidationError(
        "Cannot read ~/.config/synnax/desktop.json: ENOTDIR: not a directory",
      ),
    );
  });

  it.each([true, false])(
    "should read the real file when the config directory holds one: %s",
    (current) => {
      const home = mkdtempSync(join(tmpdir(), "synnax-home-"));
      vi.stubEnv("HOME", home);
      vi.stubEnv("USERPROFILE", home);
      try {
        const vars = {
          LOCALAPPDATA: join(home, "AppData", "Local"),
          XDG_CONFIG_HOME: join(home, ".config"),
        };
        const dir =
          {
            win32: join(vars.LOCALAPPDATA, "Synnax"),
            darwin: join(home, "Library", "Application Support", "Synnax"),
          }[process.platform as string] ?? join(vars.XDG_CONFIG_HOME, "synnax");
        const write = (d: string, port: number): void => {
          mkdirSync(d, { recursive: true });
          writeFileSync(
            join(d, "desktop.json"),
            JSON.stringify({ ...DESKTOP_FILE, port }),
          );
        };
        write(join(home, ".synnax"), 1);
        if (current) write(dir, 2);
        const system = env.nodeSystem();
        expect(env.resolveParams({}, vars, system).port).toEqual(current ? 2 : 1);
      } finally {
        vi.unstubAllEnvs();
        rmSync(home, { recursive: true });
      }
    },
  );
});

describe("nodeSystem", () => {
  it("should return undefined in a page with Node.js APIs", () => {
    vi.stubGlobal("document", {});
    onTestFinished(() => {
      vi.unstubAllGlobals();
    });
    expect(env.nodeSystem()).toBeUndefined();
  });

  it("should reject when a helper that cannot start has no streams", async () => {
    const real = process;
    // older Deno versions spawn such a child and emit the error a tick later
    const spawn = (): EventEmitter => {
      const child = new EventEmitter();
      real.nextTick(() => child.emit("error", new Error("spawn EACCES")));
      return child;
    };
    vi.stubGlobal(
      "process",
      Object.assign(Object.create(real), {
        getBuiltinModule: (id: string) =>
          id === "node:child_process" ? { spawn } : real.getBuiltinModule(id),
      }),
    );
    try {
      const system = env.nodeSystem();
      if (system == null) throw new Error("no system");
      await expect(system.run("/app/helper")).rejects.toThrow(
        new ValidationError(
          "Cannot run the key helper of Synnax Desktop at /app/helper: spawn " +
            "EACCES. Update Synnax Desktop and open it.",
        ),
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

const PEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n";

// Reads only the files in the map, and runs no program.
const files = (map: Record<string, string>): env.System => ({
  platform: "linux",
  modified: () => 0,
  readFile: (path) => map[path] ?? null,
  run: async () => null,
});

describe("resolveParams with SYNNAX_CLIENT_CA_CERT", () => {
  const system = files({
    "~/ca.pem": PEM,
    "/empty.pem": " \n",
    "/ca.der": "0\u0082\u0001",
  });

  it("should turn on TLS with the PEM text of the file", () => {
    const vars = { SYNNAX_CLIENT_CA_CERT: " ~/ca.pem\n" };
    expect(env.resolveParams({ host: "rig" }, vars, system)).toMatchObject({
      insecure: false,
      caCert: PEM,
    });
  });

  it("should take SYNNAX_CLIENT_INSECURE=false with the file", () => {
    const vars = { SYNNAX_CLIENT_INSECURE: "false", SYNNAX_CLIENT_CA_CERT: "~/ca.pem" };
    expect(env.resolveParams({ host: "rig" }, vars, system)).toMatchObject({
      insecure: false,
      caCert: PEM,
    });
  });

  it("should read SYNNAX_CA_CERT alone with a warning", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const vars = { SYNNAX_CA_CERT: "~/ca.pem" };
    expect(env.resolveParams({ host: "rig" }, vars, system).caCert).toBe(PEM);
    expect(warn).toHaveBeenCalledExactlyOnceWith(
      "SYNNAX_CA_CERT is deprecated and goes in 0.64. Use SYNNAX_CLIENT_CA_CERT.",
    );
    warn.mockRestore();
  });

  it("should ignore SYNNAX_CA_CERT when SYNNAX_CLIENT_CA_CERT is set", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    // The Core reads SYNNAX_CA_CERT as its own --ca-cert, relative to its certs folder.
    const vars = { SYNNAX_CLIENT_CA_CERT: "~/ca.pem", SYNNAX_CA_CERT: "ca.crt" };
    expect(env.resolveParams({ host: "rig" }, vars, system).caCert).toBe(PEM);
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });

  it("should name SYNNAX_CA_CERT in the error for its file", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const vars = { SYNNAX_CA_CERT: "/empty.pem" };
    expect(() => env.resolveParams({ host: "rig" }, vars, system)).toThrow(
      'SYNNAX_CA_CERT names "/empty.pem", which is empty',
    );
    vi.restoreAllMocks();
  });

  it("should take caCert in the params over the variable", () => {
    const vars = { SYNNAX_CLIENT_CA_CERT: "/missing.pem" };
    expect(
      env.resolveParams({ host: "rig", caCert: "pem" }, vars, system),
    ).toMatchObject({
      insecure: false,
      caCert: "pem",
    });
  });

  it("should ignore the variable when the params give insecure true", () => {
    const vars = { SYNNAX_CLIENT_CA_CERT: "/missing.pem" };
    const resolved = env.resolveParams({ host: "rig", insecure: true }, vars, system);
    expect(resolved.insecure).toBe(true);
    expect(resolved.caCert).toBeUndefined();
  });

  it("should fill the rest from Synnax Desktop", () => {
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: (path) =>
        path === "~/ca.pem" ? PEM : JSON.stringify({ ...DESKTOP_FILE, insecure: true }),
      run: async () => ({ status: 0, stdout: "syk_desktop\n", stderr: "" }),
    };
    expect(
      env.resolveParams({}, { SYNNAX_CLIENT_CA_CERT: "~/ca.pem" }, system),
    ).toEqual({
      host: "localhost",
      port: 9095,
      loadAPIKey: expect.any(Function),
      insecure: false,
      caCert: PEM,
    });
  });

  it.each<[string, string, env.Env]>([
    ["SYNNAX_CLIENT_INSECURE", "~/ca.pem", { SYNNAX_CLIENT_INSECURE: "true" }],
    ["SYNNAX_SECURE", "~/ca.pem", { SYNNAX_SECURE: "false" }],
    ["SYNNAX_CLIENT_INSECURE", "/missing.pem", { SYNNAX_CLIENT_INSECURE: "true" }],
  ])("should ignore SYNNAX_CA_CERT when %s is insecure, for %s", (_, path, vars) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    onTestFinished(() => {
      warn.mockRestore();
    });
    const resolved = env.resolveParams(
      { host: "rig" },
      { ...vars, SYNNAX_CA_CERT: path },
      system,
    );
    expect(resolved.insecure).toBe(true);
    expect(resolved.caCert).toBeUndefined();
    expect(warn).not.toHaveBeenCalledWith(
      expect.stringContaining("SYNNAX_CA_CERT is deprecated"),
    );
  });

  it("should ignore SYNNAX_CA_CERT when Synnax Desktop is insecure", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    onTestFinished(() => {
      warn.mockRestore();
    });
    const desktop: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: () => JSON.stringify({ ...DESKTOP_FILE, insecure: true }),
      run: async () => ({ status: 0, stdout: "syk_desktop\n", stderr: "" }),
    };
    const resolved = env.resolveParams({}, { SYNNAX_CA_CERT: "ca.crt" }, desktop);
    expect(resolved.insecure).toBe(true);
    expect(resolved.caCert).toBeUndefined();
    expect(warn).not.toHaveBeenCalled();
  });

  it("should keep caCert in the params with insecure true", () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    onTestFinished(() => {
      vi.restoreAllMocks();
    });
    const vars = { SYNNAX_CA_CERT: "~/ca.pem" };
    const params = { host: "rig", insecure: true, caCert: "pem" };
    expect(env.resolveParams(params, vars, system)).toMatchObject({
      insecure: true,
      caCert: "pem",
    });
  });

  it.each<[string, env.Env, string]>([
    [
      "the new names",
      { SYNNAX_CLIENT_INSECURE: "true", SYNNAX_CLIENT_CA_CERT: "~/ca.pem" },
      "SYNNAX_CLIENT_CA_CERT requires TLS; leave SYNNAX_CLIENT_INSECURE out or set it " +
        "to false",
    ],
    [
      "an old insecure name and a new CA name",
      { SYNNAX_SECURE: "false", SYNNAX_CLIENT_CA_CERT: "~/ca.pem" },
      "SYNNAX_CLIENT_CA_CERT requires TLS; leave SYNNAX_SECURE out or set it to true",
    ],
  ])("should name the variables it read when TLS is off with %s", (_, vars, msg) => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    onTestFinished(() => {
      vi.restoreAllMocks();
    });
    expect(() => env.resolveParams({ host: "rig" }, vars, system)).toThrow(
      ValidationError,
    );
    expect(() => env.resolveParams({ host: "rig" }, vars, system)).toThrow(msg);
  });

  it.each<[string, env.Env, env.System | undefined, string]>([
    [
      "the file does not exist",
      { SYNNAX_CLIENT_CA_CERT: "/missing.pem" },
      system,
      'SYNNAX_CLIENT_CA_CERT names "/missing.pem", which does not exist',
    ],
    [
      "the file is empty",
      { SYNNAX_CLIENT_CA_CERT: "/empty.pem" },
      system,
      'SYNNAX_CLIENT_CA_CERT names "/empty.pem", which is empty',
    ],
    [
      "the file is not PEM text",
      { SYNNAX_CLIENT_CA_CERT: "/ca.der" },
      system,
      'SYNNAX_CLIENT_CA_CERT names "/ca.der", which is not PEM text',
    ],
    [
      "the runtime has no file access",
      { SYNNAX_CLIENT_CA_CERT: "~/ca.pem" },
      undefined,
      'Cannot read SYNNAX_CLIENT_CA_CERT file "~/ca.pem": this runtime has no file access',
    ],
  ])("should reject when %s", (_, vars, system, message) => {
    expect(() => env.resolveParams({ host: "rig" }, vars, system)).toThrow(
      ValidationError,
    );
    expect(() => env.resolveParams({ host: "rig" }, vars, system)).toThrow(message);
  });

  it("should turn on TLS without reading the file when the CA is unsupported", () => {
    const deno: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: vi.fn(() => PEM),
      run: async () => null,
      caCertUnsupported: true,
    };
    const resolved = env.resolveParams(
      { host: "rig" },
      { SYNNAX_CLIENT_CA_CERT: "~/ca.pem" },
      deno,
    );
    expect(resolved.insecure).toBe(false);
    expect(resolved.caCert).toBeUndefined();
    expect(deno.readFile).not.toHaveBeenCalled();
  });

  it("should reject SYNNAX_CLIENT_INSECURE true when the CA is unsupported", () => {
    const deno: env.System = { ...system, caCertUnsupported: true };
    const vars = { SYNNAX_CLIENT_INSECURE: "true", SYNNAX_CLIENT_CA_CERT: "~/ca.pem" };
    expect(() => env.resolveParams({ host: "rig" }, vars, deno)).toThrow(
      "SYNNAX_CLIENT_CA_CERT requires TLS",
    );
  });

  it("should name the file when Deno cannot read it", () => {
    const cause = notCapable();
    const system: env.System = {
      platform: "linux",
      modified: () => 0,
      readFile: () => {
        throw cause;
      },
      run: async () => null,
    };
    let error: unknown;
    try {
      env.resolveParams({ host: "rig" }, { SYNNAX_CLIENT_CA_CERT: "/ca.pem" }, system);
    } catch (e) {
      error = e;
    }
    expect(error).toBeInstanceOf(ValidationError);
    expect(error).toHaveProperty(
      "message",
      'Cannot read SYNNAX_CLIENT_CA_CERT file "/ca.pem": Requires env access',
    );
    expect(error).toHaveProperty("cause", cause);
  });

  describe.skipIf(process.platform === "win32")("with the real file system", () => {
    it("should read a file in the home directory", () => {
      const home = mkdtempSync(join(tmpdir(), "synnax-home-"));
      vi.stubEnv("HOME", home);
      try {
        writeFileSync(join(home, "ca.pem"), PEM);
        const vars = { SYNNAX_CLIENT_CA_CERT: "~/ca.pem" };
        expect(
          env.resolveParams({ host: "rig" }, vars, env.nodeSystem()).caCert,
        ).toEqual(PEM);
      } finally {
        vi.unstubAllEnvs();
        rmSync(home, { recursive: true });
      }
    });

    it("should return null for a file that is not there", () => {
      expect(
        env.nodeSystem()?.readFile(join(tmpdir(), "synnax-missing.pem")),
      ).toBeNull();
    });
  });
});

describe("resolveParams with tlsProxy", () => {
  const PROXY = "http://127.0.0.1:5000/secret";
  const system = files({ "~/ca.pem": PEM });

  it.each<[string, env.Env]>([
    ["SYNNAX_CLIENT_CA_CERT", { SYNNAX_CLIENT_CA_CERT: "~/ca.pem" }],
    ["SYNNAX_CA_CERT", { SYNNAX_CA_CERT: "~/ca.pem" }],
    ["SYNNAX_CLIENT_INSECURE", { SYNNAX_CLIENT_INSECURE: "true" }],
    ["SYNNAX_SECURE", { SYNNAX_SECURE: "false" }],
  ])("should not read %s", (_, vars) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const resolved = env.resolveParams({ host: "rig", tlsProxy: PROXY }, vars, system);
    expect(resolved.insecure).toBe(false);
    expect(resolved.caCert).toBeUndefined();
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });

  it("should not take insecure from Synnax Desktop", () => {
    const system = desktop({ ...DESKTOP_FILE, insecure: true });
    expect(env.resolveParams({ tlsProxy: PROXY }, {}, system).insecure).toBe(false);
  });

  it("should keep a caCert of the params", () => {
    const resolved = env.resolveParams({ host: "rig", caCert: PEM, tlsProxy: PROXY });
    expect(resolved.caCert).toBe(PEM);
  });

  it.each<[string, env.Given]>([
    ["insecure true", { insecure: true }],
    ["secure false", { secure: false }],
  ])("should reject %s", (_, params) => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    expect(() =>
      env.resolveParams({ host: "rig", tlsProxy: PROXY, ...params }),
    ).toThrow(
      new ValidationError(
        "tlsProxy requires TLS; leave insecure out or set it to false",
      ),
    );
    warn.mockRestore();
  });
});
