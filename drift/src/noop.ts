// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Action, UnknownAction } from "@reduxjs/toolkit";

import type { Runtime } from "@/runtime";
import type { StoreState } from "@/state";
import { MAIN_WINDOW, type WindowProps } from "@/window";

/**
 * In some environments, such as the web browser, Drift cannot spawn new windows.
 * NoopRuntime stands in for Drift in these environments.
 */
export class NoopRuntime<
  S extends StoreState,
  A extends Action = UnknownAction,
> implements Runtime<S, A> {
  private readonly winLabel: string;

  /** @param label - The window label the runtime reports; defaults to main. */
  constructor(label: string = MAIN_WINDOW) {
    this.winLabel = label;
  }

  async emit(): Promise<void> {}

  async subscribe(): Promise<void> {}

  isMain(): boolean {
    return true;
  }

  label(): string {
    return this.winLabel;
  }

  onCloseRequested(): void {}

  async onWindowDestroyed(): Promise<void> {}

  async listLabels(): Promise<string[]> {
    return [];
  }

  async getProps(): Promise<Omit<WindowProps, "key">> {
    return {};
  }

  async create(): Promise<void> {}

  async close(): Promise<void> {}

  async focus(): Promise<void> {}

  async setMinimized(): Promise<void> {}

  async setMaximized(): Promise<void> {}

  async setVisible(): Promise<void> {}

  async setFullscreen(): Promise<void> {}

  async center(): Promise<void> {}

  async setPosition(): Promise<void> {}

  async setSize(): Promise<void> {}

  async setMinSize(): Promise<void> {}

  async setMaxSize(): Promise<void> {}

  async setResizable(): Promise<void> {}

  async setSkipTaskbar(): Promise<void> {}

  async setAlwaysOnTop(): Promise<void> {}

  async setDecorations(): Promise<void> {}

  async setTitle(): Promise<void> {}

  async configure(): Promise<void> {}
}
