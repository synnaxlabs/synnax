// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Action, UnknownAction } from "@reduxjs/toolkit";
import { NoopRuntime, type Runtime, type StoreState } from "@synnaxlabs/drift";
import { TauriRuntime, type TauriRuntimeProps } from "@synnaxlabs/drift/tauri";
import { isTauri } from "@tauri-apps/api/core";
import * as z from "zod";

export type Engine = "tauri" | "web";

export const ENGINE: Engine = isTauri() ? "tauri" : "web";

// The same as the main window's in tauri.conf.json.
const TRAFFIC_LIGHT_POSITION = { x: 12, y: 23 };
// The same as the main window's in tauri.conf.json. A suspended window stops its
// streams and their stall detection until the user shows it again.
const BACKGROUND_THROTTLING = "disabled";

export interface CreateDriftProps extends Pick<TauriRuntimeProps, "beforeClose"> {}

/** Creates the Drift runtime for the engine the Console runs in. */
export const createDrift = <S extends StoreState, A extends Action = UnknownAction>({
  beforeClose,
}: CreateDriftProps = {}): Runtime<S, A> =>
  ENGINE === "tauri"
    ? new TauriRuntime<S, A>({
        trafficLightPosition: TRAFFIC_LIGHT_POSITION,
        backgroundThrottling: BACKGROUND_THROTTLING,
        beforeClose,
      })
    : new NoopRuntime<S, A>();

/** True when the app opens no `synnax://` links, so a copied link opens nothing. */
export const LINKS_DISABLED = DESKTOP;

/** True when the app runs its own Core, so it has no login and no Core to pick. */
export const CORE_EMBEDDED = DESKTOP;

/** The name of this program in the menu bar and in the list of windows. */
export const PROGRAM_NAME = CORE_EMBEDDED ? "Synnax Desktop" : "Synnax Console";

/**
 * True when the user adds, edits, and switches between Cores: on desktop and on the
 * dev server. A page that a Core serves talks to that Core alone.
 */
export const CORE_SELECTABLE = ENGINE === "tauri" || IS_DEV;

// The desktop shell sets one of these globals in each page before the page runs.
const TLS_PROXY_GLOBAL = "__SYNNAX_TLS_PROXY__";
const TLS_PROXY_ERROR_GLOBAL = "__SYNNAX_TLS_PROXY_ERROR__";

const readTLSProxy = (): string | undefined => {
  const url: unknown = Reflect.get(globalThis, TLS_PROXY_GLOBAL);
  return typeof url === "string" ? url : undefined;
};

/**
 * The base URL of the loopback proxy of the desktop Console, which opens TLS to a CNSA
 * 2.0 Core. Undefined in a browser, and when the proxy did not start.
 */
export const TLS_PROXY = readTLSProxy();

/**
 * Why the loopback proxy of the desktop Console did not start, as the desktop shell
 * sets it. `kind` is `missing`, `unreadable`, or `no_certificate` for a bad CA file,
 * with its `path` and the `variable` that names it, else `other`. `error` holds the
 * text of the cause.
 */
const tlsProxyErrorZ = z.object({
  kind: z.enum(["missing", "unreadable", "no_certificate", "other"]),
  path: z.string().optional(),
  variable: z.string().optional(),
  error: z.string().optional(),
});
export interface TLSProxyError extends z.infer<typeof tlsProxyErrorZ> {}

const readTLSProxyError = (): TLSProxyError | undefined => {
  const value: unknown = Reflect.get(globalThis, TLS_PROXY_ERROR_GLOBAL);
  if (value == null) return undefined;
  const parsed = tlsProxyErrorZ.safeParse(value);
  if (parsed.success) return parsed.data;
  return {
    kind: "other",
    error: typeof value === "string" ? value : JSON.stringify(value),
  };
};

/**
 * Why the loopback proxy of the desktop Console did not start, such as a bad CA file.
 * Undefined in a browser, and when the proxy runs.
 */
export const TLS_PROXY_ERROR = readTLSProxyError();
