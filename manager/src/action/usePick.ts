// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";

import { Core } from "@/core";
import { Native } from "@/native";

/**
 * @returns a function that does what a person picked from the icon. Only a restart that
 * interrupts a recording asks first. Before a stop, the system asks for an
 * administrator.
 */
export const usePick = (): ((key: Core.ActionKey) => void) => {
  const bridge = Native.useBridge();
  const core = Native.useCore();
  const restart = async (): Promise<void> => {
    const interrupted = Core.listInterrupted(core);
    if (interrupted.length > 0) {
      const prompt = installation.describeRestart(interrupted);
      if (!(await bridge.ask(prompt, "Restart"))) return;
    }
    bridge.change({ type: "restart" });
  };
  return (key) => {
    switch (key) {
      case "setup":
      case "fix":
      case "window":
        return bridge.openWindow();
      case "start":
      case "retry":
        return bridge.change({ type: "start" });
      case "stop":
      case "cancel_update":
        return bridge.change({ type: key });
      case "restart":
        restart().catch(console.error);
        return;
      case "console":
        return bridge.openConsole();
      case "copy": {
        const address = core.state?.addresses.at(0);
        if (address != null) bridge.copy(Core.formatAddress(address));
        return;
      }
      case "update":
        return bridge.openWindow("update");
      case "check":
        return bridge.check();
      case "hide":
        return bridge.hideIcon();
    }
  };
};
