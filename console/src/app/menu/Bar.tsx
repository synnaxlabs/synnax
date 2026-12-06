// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { OS } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useState } from "react";

import { Command } from "@/app/command";
import { isCommand, LAYOUT } from "@/app/menu/layout";
import { createNativeMenu, type NativeMenu } from "@/app/menu/native";
import { Session } from "@/session";

// After these, a different area can provide a command, or none can.
const EVENTS = ["focusin", "focusout", "pointerup", "keyup"] as const;

const COMMAND_KEYS = LAYOUT.flatMap(({ items }) => items.filter(isCommand));

const NO_KEYS: string[] = [];

const useShown = (): boolean => {
  const os = OS.use();
  return Session.Runtime.ENGINE === "tauri" && os === "macOS";
};

/** @returns the keys of the commands the menu bar runs, or none where it shows none. */
export const useCommandKeys = (): string[] => (useShown() ? COMMAND_KEYS : NO_KEYS);

const Synced = (): null => {
  const ctx = Shortcut.useContext();
  const ctxRef = useSyncedRef(ctx);
  const handleError = Status.useErrorHandler();
  const handleErrorRef = useSyncedRef(handleError);
  const [menu, setMenu] = useState<NativeMenu | null>(null);

  useEffect(() => {
    let disposed = false;
    let built: NativeMenu | null = null;
    handleErrorRef.current(async () => {
      built = await createNativeMenu({
        commands: Command.COMMANDS,
        run: (command) => {
          ctxRef.current.run(command);
        },
      });
      if (disposed) await built.close();
      else setMenu(built);
    }, "Failed to build the menu bar");
    return () => {
      disposed = true;
      const toClose = built;
      if (toClose != null)
        handleErrorRef.current(toClose.close, "Failed to close the menu bar");
    };
  }, []);

  useEffect(() => {
    if (menu == null) return;
    let frame: number | undefined;
    const sync = () => {
      frame = undefined;
      handleErrorRef.current(
        async () => await menu.sync(ctxRef.current),
        "Failed to update the menu bar",
      );
    };
    // Waits a frame, so that the page has drawn what the event changed.
    const schedule = () => {
      if (frame == null) frame = requestAnimationFrame(sync);
    };
    // The menu bar belongs to the whole program, so the focused window shows its own.
    const show = () => {
      schedule();
      handleErrorRef.current(menu.show, "Failed to show the menu bar");
    };
    if (document.hasFocus()) show();
    for (const event of EVENTS) document.addEventListener(event, schedule, true);
    window.addEventListener("focus", show);
    const stop = ctxRef.current.onChange(schedule);
    return () => {
      for (const event of EVENTS) document.removeEventListener(event, schedule, true);
      window.removeEventListener("focus", show);
      stop();
      if (frame != null) cancelAnimationFrame(frame);
    };
  }, [menu]);

  // A change of keys in Settings gives a new context.
  useEffect(() => {
    if (menu == null) return;
    handleError(async () => await menu.sync(ctx), "Failed to update the menu bar");
  }, [menu, ctx]);

  return null;
};

/**
 * The macOS menu bar of the desktop Console, built from the commands. An item is gray
 * while no active area provides its command, and it shows the keys that run the
 * command now. Mount one in each window, beside the window's command handlers.
 */
export const Bar = (): ReactElement | null => (useShown() ? <Synced /> : null);
