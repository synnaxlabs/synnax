// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";
import { Icon } from "@synnaxlabs/lyra/icon";
import { TimeSpan } from "@synnaxlabs/x";

import { Command } from "@/platform/command";
import { Session } from "@/session";

const useClose = (): (() => void) => {
  const dispatch = Session.useDispatch();
  return () => dispatch(Drift.closeWindow({}));
};

// The key must be held this long, so that quick presses that close tabs never close the
// window.
const CLOSE_HOLD = TimeSpan.milliseconds(350);

const useHoldToClose = (): (() => void) => {
  const close = useClose();
  return () => {
    const stop = () => {
      clearTimeout(timeout);
      window.removeEventListener("keyup", stop);
      window.removeEventListener("blur", stop);
    };
    const timeout = setTimeout(() => {
      stop();
      close();
    }, CLOSE_HOLD.milliseconds);
    window.addEventListener("keyup", stop);
    window.addEventListener("blur", stop);
  };
};

// A page cannot close the browser tab that holds it.
const useIsTauri = (): boolean => Session.Runtime.ENGINE === "tauri";

const CloseCommand = Command.create({
  key: "window_close",
  name: "Close window",
  aliases: ["exit", "quit"],
  icon: <Icon.CloseWindow />,
  useOnSelect: useClose,
  useOnKey: useHoldToClose,
  useVisible: useIsTauri,
  keys: ["Mod+W"],
  job: "Tabs",
});

export const COMMANDS = [CloseCommand];
