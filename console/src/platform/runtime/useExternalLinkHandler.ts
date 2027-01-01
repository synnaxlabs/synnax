// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { open } from "@tauri-apps/plugin-shell";
import { useEffect } from "react";

import { Session } from "@/session";

const MIDDLE_BUTTON = 1;

const handle = (e: MouseEvent) => {
  // A right-click is also an auxclick. It opens no link in a browser.
  if (e.type === "auxclick" && e.button !== MIDDLE_BUTTON) return;
  if (!(e.target instanceof Element)) return;
  const a = e.target.closest("a");
  if (a == null || a.target !== "_blank" || a.href === "") return;
  e.preventDefault();
  e.stopPropagation();
  open(a.href).catch((err: unknown) => console.error(`failed to open ${a.href}`, err));
};

/**
 * Opens `<a target="_blank">` clicks in the system browser, because the Tauri WebView
 * drops them. In the browser build, the hook does nothing.
 */
export const useExternalLinkHandler = (): void => {
  useEffect(() => {
    if (Session.Runtime.ENGINE !== "tauri") return;
    document.addEventListener("click", handle, true);
    document.addEventListener("auxclick", handle, true);
    return () => {
      document.removeEventListener("click", handle, true);
      document.removeEventListener("auxclick", handle, true);
    };
  }, []);
};
