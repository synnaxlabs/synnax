// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ChildProcess } from "node:child_process";

import { errors, runtime, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import { ValidationError } from "@/errors";

/** Environment variables, such as `process.env`. */
export type Env = Readonly<Record<string, string | undefined>>;

/** The client parameters that the environment variables can fill. */
export interface Given {
  host?: string;
  port?: number | string;
  apiKey?: string;
  username?: string;
  password?: string;
  token?: string;
  oidc?: object;
  insecure?: boolean;
  /** The inverse of insecure. Deprecated, and removed in 0.64. */
  secure?: boolean;
  caCert?: string;
  tlsProxy?: string;
}

/** The output of a program that ran to its end. */
export interface Run {
  status: number | null;
  stdout: string;
  stderr: string;
}

/** The access to the operating system that finds Synnax Desktop and CA files. */
export interface System {
  /** The operating system, as `process.platform` names it. */
  platform: string;
  /**
   * Returns the text of the file at path, or null when there is no file. A leading `~`
   * is the home directory.
   */
  readFile: (path: string) => string | null;
  /**
   * Returns when the file at path was last modified, in milliseconds since the epoch. A
   * leading `~` is the home directory.
   */
  modified: (path: string) => number;
  /**
   * Runs the program at path with no arguments. Resolves null if there is none. The
   * signal stops the program.
   */
  run: (path: string, signal?: AbortSignal) => Promise<Run | null>;
  /**
   * True in Deno, where TLS trusts only the store that --cert or DENO_CERT fills, so
   * the SYNNAX_CLIENT_CA_CERT file is not read.
   */
  caCertUnsupported?: boolean;
}

interface Resolved {
  host: string;
  port: number | string;
  apiKey?: string;
  /** Loads the API key from Synnax Desktop, when no other source gives one. */
  loadAPIKey?: (signal?: AbortSignal) => Promise<string>;
  insecure: boolean;
  caCert?: string;
}

interface Desktop {
  host: string;
  port: number;
  insecure: boolean;
  loadAPIKey: (signal?: AbortSignal) => Promise<string>;
}

const DEFAULT_PORT = 9090;
const TRUE = ["1", "true", "yes"];
const FALSE = ["0", "false", "no"];

const NO_HOST_MSG = "give a host, or set SYNNAX_CLIENT_HOST";
const NO_HOST_PAGE_MSG = "give a host";
const DENIED_MSG = "Deno has no permission to look for Synnax Desktop";
const OLD_DESKTOP_MSG =
  "Synnax Desktop saved its API key in an older format. Update Synnax Desktop and " +
  "open it.";
const NOT_RUNNING_MSG =
  "Synnax Desktop is not running. Open it and try again. To connect to another Core, " +
  "give a host and a port.";
// A locked keychain can make the key helper wait for a password.
const HELPER_TIMEOUT = TimeSpan.seconds(60);

// Synnax Desktop writes secure, the inverse of insecure.
const desktopFileZ = z
  .object({
    host: z.string(),
    port: z.number(),
    insecure: z.boolean().optional(),
    secure: z.boolean().optional(),
    api_key_helper: z.string(),
  })
  .refine((f) => f.insecure != null || f.secure != null);

const isNotFound = (e: Error | undefined): boolean =>
  e != null && "code" in e && e.code === "ENOENT";

// Deno throws NotCapable when the script has no permission. Its message names the flag.
const isNotCapable = (err: Error): boolean => err.name === "NotCapable";

// Values from env files and secrets often carry a trailing newline, and an empty value
// usually means an unset variable in Docker Compose or CI.
const read = (env: Env, name: string): string => {
  try {
    return env[name]?.trim() ?? "";
  } catch (e) {
    const err = errors.fromUnknown(e);
    if (isNotCapable(err)) return "";
    throw err;
  }
};

const readString = (env: Env, name: string): string | undefined => {
  const value = read(env, name);
  return value === "" ? undefined : value;
};

const readPort = (env: Env, name: string): number | undefined => {
  const raw = read(env, name);
  if (raw === "") return undefined;
  const port = /^\d+$/.test(raw) ? Number(raw) : 0;
  if (port < 1 || port > 65535)
    throw new ValidationError(`${name} must be a port from 1 to 65535, not "${raw}"`);
  return port;
};

const readBoolean = (env: Env, name: string): boolean | undefined => {
  const raw = read(env, name);
  if (raw === "") return undefined;
  const value = raw.toLowerCase();
  if (TRUE.includes(value)) return true;
  if (FALSE.includes(value)) return false;
  throw new ValidationError(`${name} must be true or false, not "${raw}"`);
};

/** The deprecated secure option, its replacement insecure, and the TLS proxy. */
export interface InsecureParams {
  insecure?: boolean;
  /** The inverse of insecure. Deprecated, and removed in 0.64. */
  secure?: boolean;
  /** The base URL of a TLS proxy to the Core, which requires TLS. */
  tlsProxy?: string;
}

/**
 * @param options.warn - Whether the deprecated secure alone logs a warning. A caller
 * that resolves the same params again and again, such as a check loop, passes false.
 * @returns insecure, or the inverse of the deprecated secure. Undefined when neither
 * is given.
 * @throws {ValidationError} if insecure and secure are both given and disagree, or if
 * tlsProxy is given and either one turns TLS off.
 */
export const resolveInsecure = (
  params: InsecureParams,
  options: { warn?: boolean } = {},
): boolean | undefined => {
  const insecure = resolveInsecureOnly(params, options);
  if (insecure === true && params.tlsProxy != null)
    throw new ValidationError(
      "tlsProxy requires TLS; leave insecure out or set it to false",
    );
  return insecure;
};

const resolveInsecureOnly = (
  { insecure, secure }: InsecureParams,
  { warn = true }: { warn?: boolean },
): boolean | undefined => {
  if (secure == null) return insecure;
  if (insecure === secure)
    throw new ValidationError("insecure and secure disagree. Give insecure only.");
  // Both names that agree serve clients older and newer than 0.63 at once.
  if (insecure != null) return insecure;
  if (warn)
    console.warn(
      "secure is deprecated and goes in 0.64. Use insecure: true in place of " +
        "secure: false.",
    );
  return !secure;
};

interface Variable<T> {
  name: string;
  value: T;
}

interface Renamed<T> {
  name: string;
  deprecated: string;
  parse: (env: Env, name: string) => T | undefined;
  /** Maps a value of the deprecated name to the new one, for a name that inverts. */
  convert?: (value: T) => T;
  /** How to move from the deprecated name. Defaults to "Use <name>". */
  replacement?: string;
}

// The deprecated name applies only when the new one is unset and skipDeprecated is
// false, and is not read otherwise: the Core reads SYNNAX_ variables as its own flags,
// so a shell can hold them for it.
const readRenamed = <T>(
  env: Env,
  { name, deprecated, parse, convert = (v) => v, replacement }: Renamed<T>,
  skipDeprecated: boolean = false,
): Variable<T> | undefined => {
  const value = parse(env, name);
  if (value != null) return { name, value };
  if (skipDeprecated) return undefined;
  const old = parse(env, deprecated);
  if (old == null) return undefined;
  const use = replacement ?? `Use ${name}`;
  console.warn(`${deprecated} is deprecated and goes in 0.64. ${use}.`);
  return { name: deprecated, value: convert(old) };
};

const HOST: Renamed<string> = {
  name: "SYNNAX_CLIENT_HOST",
  deprecated: "SYNNAX_HOST",
  parse: readString,
};

const PORT: Renamed<number> = {
  name: "SYNNAX_CLIENT_PORT",
  deprecated: "SYNNAX_PORT",
  parse: readPort,
};

const API_KEY: Renamed<string> = {
  name: "SYNNAX_CLIENT_API_KEY",
  deprecated: "SYNNAX_API_KEY",
  parse: readString,
};

const CA_CERT: Renamed<string> = {
  name: "SYNNAX_CLIENT_CA_CERT",
  deprecated: "SYNNAX_CA_CERT",
  parse: readString,
};

const INSECURE: Renamed<boolean> = {
  name: "SYNNAX_CLIENT_INSECURE",
  deprecated: "SYNNAX_SECURE",
  parse: readBoolean,
  convert: (secure) => !secure,
  replacement: "Use SYNNAX_CLIENT_INSECURE=true in place of SYNNAX_SECURE=false",
};

const isAbsolute = (path: string, platform: string): boolean =>
  platform === "win32" ? /^([a-z]:[\\/]|\\\\)/i.test(path) : path.startsWith("/");

// Returns desktop.json in the OS config folder, then in ~/.synnax, which every Synnax
// Desktop writes.
const desktopFiles = (env: Env, platform: string): string[] => {
  const dir = (name: string, fallback: string): string => {
    const value = read(env, name);
    return isAbsolute(value, platform) ? value : fallback;
  };
  if (platform === "win32")
    return [
      `${dir("LOCALAPPDATA", "~\\AppData\\Local")}\\Synnax\\desktop.json`,
      "~\\.synnax\\desktop.json",
    ];
  const current =
    platform === "darwin"
      ? "~/Library/Application Support/Synnax"
      : `${dir("XDG_CONFIG_HOME", "~/.config")}/synnax`;
  return [`${current}/desktop.json`, "~/.synnax/desktop.json"];
};

// Reads the file that was modified last. A missing file means no Synnax Desktop, so the
// message does not name it. A Deno permission error names the flag that hid it.
const readDesktopFile = (system: System, env: Env): [string, string] => {
  // Synnax Desktop 1.1 writes only the legacy file, so the newer copy is the current
  // one. Read only the first path when 0.62 support ends.
  let denied: Error | undefined;
  const failed: [string, Error][] = [];
  let latest: [number, string, string] | undefined;
  for (const path of desktopFiles(env, system.platform)) {
    let read: [number, string] | undefined;
    try {
      const text = system.readFile(path);
      if (text != null) read = [system.modified(path), text];
    } catch (e) {
      const err = errors.fromUnknown(e);
      if (isNotCapable(err)) denied ??= err;
      else failed.push([path, err]);
      continue;
    }
    if (read != null && (latest == null || read[0] > latest[0]))
      latest = [read[0], path, read[1]];
  }
  if (latest != null) return [latest[1], latest[2]];
  if (failed.length === 0 && denied != null)
    throw new ValidationError(`${NO_HOST_MSG}. ${DENIED_MSG}: ${denied.message}`, {
      cause: denied,
    });
  if (failed.length === 0) throw new ValidationError(NO_HOST_MSG);
  throw new ValidationError(
    failed.map(([path, err]) => `Cannot read ${path}: ${err.message}`).join(". "),
    { cause: failed[failed.length - 1][1] },
  );
};

// The user chose this file, so unlike the file of Synnax Desktop, a Deno permission
// error is not the same as no file.
const readCA = (
  system: System | undefined,
  { name, value: path }: Variable<string>,
): string => {
  const cannotRead = (reason: string, cause?: Error): ValidationError =>
    new ValidationError(`Cannot read ${name} file "${path}": ${reason}`, { cause });
  if (system == null) throw cannotRead("this runtime has no file access");
  let text: string | null;
  try {
    text = system.readFile(path);
  } catch (e) {
    const err = errors.fromUnknown(e);
    throw cannotRead(err.message, err);
  }
  if (text == null)
    throw new ValidationError(`${name} names "${path}", which does not exist`);
  if (text.trim() === "")
    throw new ValidationError(`${name} names "${path}", which is empty`);
  if (!text.includes("-----BEGIN CERTIFICATE-----"))
    throw new ValidationError(`${name} names "${path}", which is not PEM text`);
  return text;
};

const resolveTLS = (
  params: Given,
  env: Env,
  system: System | undefined,
  desktop: Desktop | undefined,
): Pick<Resolved, "insecure" | "caCert"> => {
  const insecure = resolveInsecure(params);
  if (insecure != null || params.caCert != null || params.tlsProxy != null)
    return { insecure: insecure ?? false, caCert: params.caCert };
  const envInsecure = readRenamed(env, INSECURE);
  const inherited = envInsecure?.value ?? desktop?.insecure ?? false;
  // A shell can hold SYNNAX_CA_CERT for the Core, so an insecure client skips it.
  const path = readRenamed(env, CA_CERT, inherited);
  if (path == null) return { insecure: inherited };
  if (envInsecure?.value === true) {
    const tls = envInsecure.name === INSECURE.deprecated ? "true" : "false";
    throw new ValidationError(
      `${path.name} requires TLS; leave ${envInsecure.name} out or set it to ${tls}`,
    );
  }
  if (system?.caCertUnsupported === true) return { insecure: false };
  return { insecure: false, caCert: readCA(system, path) };
};

const runHelper = async (
  system: System,
  helper: string,
  signal?: AbortSignal,
): Promise<Run | null> => {
  try {
    return await system.run(helper, signal);
  } catch (e) {
    const err = errors.fromUnknown(e);
    if (!isNotCapable(err)) throw err;
    throw new ValidationError(
      `Cannot run the key helper of Synnax Desktop: ${err.message}`,
      { cause: err },
    );
  }
};

const readKey = async (
  system: System,
  helper: string,
  signal?: AbortSignal,
): Promise<string> => {
  const out = await runHelper(system, helper, signal);
  if (out == null) throw new ValidationError(NOT_RUNNING_MSG);
  if (out.status !== 0)
    throw new ValidationError(
      out.stderr.trim() || "The key helper of Synnax Desktop failed",
    );
  return out.stdout.trim();
};

const loadDesktop = (system: System | undefined, env: Env): Desktop => {
  if (system == null) throw new ValidationError(NO_HOST_MSG);
  const [path, text] = readDesktopFile(system, env);
  const unreadable = `Cannot read ${path}. Update Synnax Desktop and open it.`;
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (e) {
    throw new ValidationError(unreadable, { cause: e });
  }
  if (typeof raw === "object" && raw != null && "api_key" in raw)
    throw new ValidationError(OLD_DESKTOP_MSG);
  const parsed = desktopFileZ.safeParse(raw);
  if (!parsed.success) throw new ValidationError(unreadable, { cause: parsed.error });
  const { host, port, insecure, secure, api_key_helper: helper } = parsed.data;
  return {
    host,
    port,
    insecure: insecure ?? secure === false,
    loadAPIKey: async (signal) => await readKey(system, helper, signal),
  };
};

/**
 * Returns the access to the operating system in Node.js, Deno, and Bun, or undefined
 * in a page, such as a browser or an Electron renderer with nodeIntegration. Loads no
 * module until a method runs.
 * @param helperTimeout - How long the key helper of Synnax Desktop may run.
 */
export const nodeSystem = (
  helperTimeout: TimeSpan = HELPER_TIMEOUT,
): System | undefined => {
  const proc = globalThis.process;
  if (proc?.getBuiltinModule == null || !runtime.usesNodeNetwork()) return undefined;
  const expand = (path: string): string => {
    const paths = proc.getBuiltinModule("node:path");
    const home =
      path === "~" || path.startsWith("~/") || path.startsWith(`~${paths.sep}`);
    return home
      ? paths.join(proc.getBuiltinModule("node:os").homedir(), path.slice(1))
      : path;
  };
  return {
    platform: proc.platform,
    modified: (path) => proc.getBuiltinModule("node:fs").statSync(expand(path)).mtimeMs,
    caCertUnsupported: "Deno" in globalThis,
    readFile: (path) => {
      try {
        return proc.getBuiltinModule("node:fs").readFileSync(expand(path), "utf8");
      } catch (e) {
        const err = errors.fromUnknown(e);
        if (isNotFound(err)) return null;
        throw err;
      }
    },
    run: async (path, signal) =>
      await new Promise((resolve, reject) => {
        const timeout = AbortSignal.timeout(helperTimeout.milliseconds);
        const stop = signal == null ? timeout : AbortSignal.any([signal, timeout]);
        // older Deno versions give a child that failed to spawn no streams
        const child: ChildProcess = proc
          .getBuiltinModule("node:child_process")
          .spawn(path, { signal: stop });
        let stdout = "";
        let stderr = "";
        child.on("error", (err) => {
          if (isNotFound(err)) return resolve(null);
          if (isNotCapable(err)) return reject(err);
          if (signal?.aborted === true)
            return reject(
              new Error(`Stopped the key helper of Synnax Desktop at ${path}`, {
                cause: err,
              }),
            );
          if (timeout.aborted)
            return reject(
              new ValidationError(
                `The key helper of Synnax Desktop at ${path} did not finish in ` +
                  `${helperTimeout.toString()}`,
              ),
            );
          reject(
            new ValidationError(
              `Cannot run the key helper of Synnax Desktop at ${path}: ` +
                `${err.message}. Update Synnax Desktop and open it.`,
              { cause: err },
            ),
          );
        });
        child.on("close", (status) => resolve({ status, stdout, stderr }));
        child.stdout?.setEncoding("utf8").on("data", (d: string) => (stdout += d));
        child.stderr?.setEncoding("utf8").on("data", (d: string) => (stderr += d));
      }),
  };
};

/**
 * Fills each connection parameter from the params, then its environment variable, then
 * Synnax Desktop when neither gives a host, then its default (port 9090, insecure
 * false). The API key comes from SYNNAX_CLIENT_API_KEY or Synnax Desktop only when the
 * params give no credentials, token, or OpenID Connect code. The key of Synnax Desktop
 * comes as loadAPIKey, which runs its key helper and rejects with a ValidationError if
 * the helper is gone, fails, or does not finish in time. Insecure and the CA
 * certificate come as a pair from the first source that sets either one: the params
 * (insecure, caCert, or tlsProxy, which turns TLS on), then the variables
 * (SYNNAX_CLIENT_INSECURE, and SYNNAX_CLIENT_CA_CERT as the path of a PEM file), then
 * Synnax Desktop. The deprecated secure gives the opposite of insecure and logs a
 * warning. Secure throws when insecure disagrees, and insecure true throws with
 * tlsProxy. Each variable also reads its deprecated name (SYNNAX_HOST, SYNNAX_PORT,
 * SYNNAX_API_KEY, SYNNAX_CA_CERT, and SYNNAX_SECURE as the inverse of
 * SYNNAX_CLIENT_INSECURE), with a warning, only when the new name is unset. The one
 * exception to the order is the deprecated SYNNAX_CA_CERT: when a variable or Synnax
 * Desktop turns TLS off, the client ignores it, with no warning. When
 * system.caCertUnsupported is true, SYNNAX_CLIENT_CA_CERT turns TLS on but its file is
 * not read. Reads only the variables of missing fields. Variable values are trimmed,
 * and an empty value is unset. In Deno, a variable the script has no permission to read
 * is unset.
 * @param vars - The environment variables. Undefined in a runtime that has none, such
 * as a page.
 * @param system - Finds Synnax Desktop and reads the SYNNAX_CLIENT_CA_CERT file.
 * Undefined in a runtime that cannot.
 * @throws {ValidationError} If no host is given, set, or saved by Synnax Desktop, if
 * SYNNAX_CLIENT_PORT, SYNNAX_CLIENT_INSECURE, or a deprecated name it reads is not
 * valid, if insecure and secure disagree, if SYNNAX_CLIENT_CA_CERT is set with
 * SYNNAX_CLIENT_INSECURE true, if the SYNNAX_CLIENT_CA_CERT file is missing, empty, not
 * PEM text, or cannot be read, if the desktop.json of Synnax Desktop cannot be read, or
 * if Synnax Desktop is too old. Reads the desktop.json of the config directory of the
 * OS or of ~/.synnax that was modified last. In Deno, a missing permission to read the
 * file is the same as no file, and the message names the permission.
 */
export const resolveParams = <P extends Given>(
  params: P,
  vars?: Env,
  system?: System,
): Omit<Omit<P, "secure">, keyof Resolved> & Resolved => {
  const env = vars ?? {};
  const given =
    params.host != null && params.host !== ""
      ? params.host
      : (readRenamed(env, HOST)?.value ?? "");
  if (given === "" && vars == null && system == null)
    throw new ValidationError(NO_HOST_PAGE_MSG);
  const desktop = given === "" ? loadDesktop(system, env) : undefined;
  const { apiKey, username, password, token, oidc } = params;
  const credentials = apiKey ?? username ?? password ?? token ?? oidc;
  let key = apiKey;
  let loadAPIKey: (() => Promise<string>) | undefined;
  if (credentials == null) {
    const envKey = readRenamed(env, API_KEY)?.value;
    if (envKey != null) key = envKey;
    else loadAPIKey = desktop?.loadAPIKey;
  }
  const { secure: _, ...rest } = params;
  return {
    ...rest,
    host: desktop?.host ?? given,
    port: params.port ?? readRenamed(env, PORT)?.value ?? desktop?.port ?? DEFAULT_PORT,
    apiKey: key,
    loadAPIKey,
    ...resolveTLS(params, env, system, desktop),
  };
};
