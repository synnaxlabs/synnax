// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";

import type { Core } from "@/core";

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
  /**
   * Looks for the data of older Cores that a person started by hand, with what that
   * person can read. It changes nothing.
   * @returns what it found, first the folder of a Core that runs, then the one used
   * last.
   */
  findData: () => Promise<installation.OlderData[]>;
  /**
   * Lets the person choose the folder with the data of an older Core.
   * @returns what the folder holds, or null when the person chose none. It rejects with
   * the reason when the folder has no data of a Core.
   */
  chooseData: () => Promise<installation.OlderData | null>;
  /** @returns the path of the home folder of the person. */
  readHome: () => Promise<string>;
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
  closePanel: () => void;
  /** Gives the panel the height of its page, in CSS pixels. */
  resizePanel: (height: number) => void;
  showIcon: () => void;
  hideIcon: () => void;
}
