// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { invoke } from "@tauri-apps/api/core";

import type { Bridge } from "@/native/bridge";
import { pretend, pretendSnapshot } from "@/native/pretend";

/** @returns the native side of the program that shows this page. */
export const tauri = (): Bridge => ({
  ...pretend(pretendSnapshot()),
  openWindow: async () => await invoke("open_window"),
  closePanel: async () => await invoke("close_panel"),
  resizePanel: async (height) => await invoke("resize_panel", { height }),
});
