// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";
import { useSelectWindow } from "@synnaxlabs/drift/react";
import { Status } from "@synnaxlabs/lyra/status";
import { useSyncExternalStore } from "react";

import { Session } from "@/session";

/**
 * What the page can do about full screen. In "browser", the person made the whole
 * browser full screen, as F11 does, and a page cannot end that.
 */
type PageState = "unsupported" | "off" | "on" | "browser";

const DISPLAY_MODE = "(display-mode: fullscreen)";

const getPageState = (): PageState => {
  if (document.fullscreenElement != null) return "on";
  // An iPhone, or a frame with no permission, has no full screen for a page.
  if (!document.fullscreenEnabled) return "unsupported";
  return window.matchMedia(DISPLAY_MODE).matches ? "browser" : "off";
};

const subscribePageState = (notify: () => void): (() => void) => {
  if (!document.fullscreenEnabled) return () => {};
  const query = window.matchMedia(DISPLAY_MODE);
  document.addEventListener("fullscreenchange", notify);
  query.addEventListener("change", notify);
  return () => {
    document.removeEventListener("fullscreenchange", notify);
    query.removeEventListener("change", notify);
  };
};

export interface UseFullScreenReturn {
  /** Whether the window fills the screen now, however it got there. */
  fullScreen: boolean;
  /** Whether the Console can enter or exit full screen now. */
  available: boolean;
  /** Enters full screen, or exits it. */
  toggle: () => void;
}

/** @returns the full-screen state of this window, and the means to change it. */
export const useFullScreen = (): UseFullScreenReturn => {
  const dispatch = Session.useDispatch();
  const handleError = Status.useErrorHandler();
  const nativeFullScreen = useSelectWindow()?.fullscreen === true;
  const page = useSyncExternalStore(subscribePageState, getPageState);
  if (Session.Runtime.ENGINE === "tauri")
    return {
      fullScreen: nativeFullScreen,
      available: true,
      toggle: () => {
        dispatch(Drift.setWindowFullscreen({}));
      },
    };
  return {
    fullScreen: page === "on" || page === "browser",
    available: page === "on" || page === "off",
    toggle: () => {
      // A person can leave with Esc just before this runs, so the last render can be
      // out of date.
      if (document.fullscreenElement != null)
        handleError(
          async () => await document.exitFullscreen(),
          "Failed to exit full screen",
        );
      // The root element holds the dialogs and menus too.
      else
        handleError(
          async () => await document.documentElement.requestFullscreen(),
          "Failed to enter full screen",
        );
    },
  };
};
