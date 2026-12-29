// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { caseconv } from "@synnaxlabs/x";
import { invoke, type InvokeArgs } from "@tauri-apps/api/core";
import { type EventCallback, listen } from "@tauri-apps/api/event";
import { homeDir } from "@tauri-apps/api/path";

import { Core } from "@/core";
import type { Bridge } from "@/native/bridge";

const send = (command: string, args?: InvokeArgs): void => {
  invoke(command, args).catch(console.error);
};

/**
 * Calls onValue with the value that the command returns now, and with each one that the
 * event of the same name carries.
 */
const watch = (name: string, onValue: (value: unknown) => void): (() => void) => {
  let ended = false;
  let unlisten: (() => void) | undefined;
  const handle: EventCallback<unknown> = ({ payload }) => {
    if (!ended) onValue(payload);
  };
  const start = async (): Promise<void> => {
    const stop = await listen(name, handle);
    if (ended) return stop();
    unlisten = stop;
    // Listening first misses no value between the two.
    const value = await invoke(name);
    if (!ended) onValue(value);
  };
  start().catch(console.error);
  return () => {
    ended = true;
    unlisten?.();
  };
};

/** @returns the native side of the program that shows this page. */
export const tauri = (): Bridge => ({
  platform: navigator.userAgent.includes("Windows") ? "windows" : "macos",
  watchCore: (onChange) =>
    watch("core", (value) =>
      onChange(Core.snapshotZ.parse(caseconv.snakeToCamel(value))),
    ),
  watchQuestion: (onAsk) =>
    watch("question", (value) => {
      if (value != null) onAsk(Core.questionZ.parse(value));
    }),
  change: (change, password) =>
    send("change", { change: caseconv.camelToSnake(change), password }),
  check: () => send("check"),
  checkRelease: () => send("check_release"),
  chooseFile: () => send("choose_file"),
  chooseFolder: () => send("choose_folder"),
  findData: async () =>
    installation.olderDataZ
      .array()
      .parse(caseconv.snakeToCamel(await invoke("find_data"))),
  chooseData: async () =>
    installation.olderDataZ
      .nullable()
      .parse(caseconv.snakeToCamel(await invoke("choose_data"))),
  readHome: homeDir,
  dismissUpdate: () => send("dismiss_update"),
  dismissMove: () => send("dismiss_move"),
  saveCertificate: () => send("save_certificate"),
  readNetworks: async () => Core.networkZ.array().parse(await invoke("networks")),
  showData: () => send("show_data"),
  showOldData: () => send("show_old_data"),
  showSettings: () => send("show_settings"),
  openConsole: () => send("open_console"),
  openWindow: (question) => send("open_window", { question }),
  closePanel: () => send("close_panel"),
  resizePanel: (height) => send("resize_panel", { height }),
  showIcon: () => send("show_icon"),
  hideIcon: () => send("hide_icon"),
});
