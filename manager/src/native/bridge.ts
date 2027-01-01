// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client/installation/internal";
import type { Status } from "@synnaxlabs/lyra/status";

import type { Core } from "@/core";

/** One line of the menu that the icon opens on macOS. */
export type MenuEntry =
  /** What the Core does, beside its name. */
  | { type: "state"; name: string; title: string; variant: Status.Variant }
  /** A small line under the state. */
  | { type: "note"; text: string; failed: boolean; end?: string }
  | ({ type: "progress" } & Core.Progress)
  /** The heading of the lines after it. */
  | { type: "title"; text: string }
  | { type: "recording"; text: string; end?: string }
  | { type: "separator" }
  | {
      type: "action";
      key: Core.ActionKey;
      label: string;
      /** A small line under the label. */
      note?: string;
      disabled: boolean;
    };

/** What the pages of the tool ask of its native side. */
export interface Bridge {
  platform: "macos" | "windows";
  /**
   * Calls onChange with the state of the Core now, and again at each change.
   * @returns a function that ends the calls.
   */
  watchCore: (onChange: (snapshot: Core.Snapshot) => void) => () => void;
  /**
   * Calls onAsk with each question that the panel hands to the window, one from before
   * this call included.
   * @returns a function that ends the calls.
   */
  watchQuestion: (onAsk: (question: Core.Question) => void) => () => void;
  /**
   * Asks the system for the change. The snapshot tells how it goes. After a setup, the
   * Console opens in the browser.
   * @param password - The first password, for a setup. No snapshot ever holds it.
   */
  change: (change: Core.Change, password?: string) => void;
  /** Reads the state of the Core again now. */
  check: () => void;
  /** Looks for a new release now. The snapshot tells what it finds. */
  checkRelease: () => void;
  /** Lets the person choose a file, then asks in the window whether to install it. */
  chooseFile: () => void;
  /** Lets the person choose a folder, then asks in the window whether to use it. */
  chooseFolder: () => void;
  /** Hides the error of the last update, also after the tool starts again. */
  dismissUpdate: () => void;
  /** Hides the result of the last move, also after the tool starts again. */
  dismissMove: () => void;
  /** Lets the person save a copy of the certificate that other computers must trust. */
  saveCertificate: () => void;
  /** @returns the networks that this computer is on now. */
  readNetworks: () => Promise<Core.Network[]>;
  /** Shows the folder with the data of the Core in the file manager of the system. */
  showData: () => void;
  /** Shows the folder that held the data before the last move, like showData. */
  showOldData: () => void;
  /**
   * Shows the settings file of the Core in Finder. On Windows, opens it in Notepad once
   * an administrator approves, because its folder is closed.
   */
  showSettings: () => void;
  /** Opens the Console of this Core in the browser. */
  openConsole: () => void;
  /** Opens the window, or brings it to the front, and asks the question in it. */
  openWindow: (question?: Core.Question) => void;
  /**
   * Asks the person in a small dialog of the system.
   * @param confirm - The label of the button that says yes.
   * @returns whether the person said yes.
   */
  ask: (prompt: installation.Prompt, confirm: string) => Promise<boolean>;
  /** Tells the person in a small dialog of the system, unless a page is in view. */
  tell: (prompt: installation.Prompt) => void;
  /** Puts the text on the clipboard. Only macOS has it. */
  copy: (text: string) => void;
  /** Makes the menu of the icon hold the entries. Only macOS has it. */
  showMenu: (entries: MenuEntry[]) => void;
  /**
   * Calls onPick with each action that a person picks from the menu of the icon.
   * @returns a function that ends the calls.
   */
  watchMenu: (onPick: (key: Core.ActionKey) => void) => () => void;
  /** Closes the panel. Only Windows has it. */
  closePanel: () => void;
  /** Gives the panel the height of its page, in CSS pixels. Only Windows has it. */
  resizePanel: (height: number) => void;
  showIcon: () => void;
  hideIcon: () => void;
}
