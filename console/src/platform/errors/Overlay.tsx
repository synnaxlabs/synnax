// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/errors/Overlay.css";

import { Button } from "@synnaxlabs/lyra/button";
import { CSS as PCSS } from "@synnaxlabs/lyra/css";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Window } from "@synnaxlabs/lyra/window";
import { Errors, OS, Synnax } from "@synnaxlabs/pluto";
import type { record, runtime } from "@synnaxlabs/x";
import { getVersion } from "@tauri-apps/api/app";
import { getCurrentWindow } from "@tauri-apps/api/window";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/platform/css";
import { Shell } from "@/platform/shell";
import { Session } from "@/session";

export interface OverlayProps extends PropsWithChildren {}

interface ExtraErrorInfo extends record.Unknown {
  consoleVersion: string;
  coreVersion: string;
}

const useExtraErrorInfo = (): ExtraErrorInfo => {
  // A throw from these hooks bubbles to OverlayWithoutStore.
  const consoleVersion = Session.Version.use();
  const connectionStatus = Synnax.useConnectionStatus();
  const extraInfo: ExtraErrorInfo = {
    consoleVersion: "unknown",
    coreVersion: "unknown",
  };
  if (consoleVersion != null) extraInfo.consoleVersion = consoleVersion;
  if (connectionStatus?.details.nodeVersion != null)
    extraInfo.coreVersion = connectionStatus.details.nodeVersion;
  return extraInfo;
};

const FallbackRenderWithStore = ({ error }: Errors.FallbackProps): ReactElement => {
  const dispatch = Session.useDispatch();
  const extraInfo = useExtraErrorInfo();

  const handleTryAgain = (): void => {
    dispatch(Session.Persist.revertState());
  };
  const handleClear = (): void => {
    dispatch(Session.Persist.clearState());
  };

  return (
    <FallBackRenderContent<ExtraErrorInfo>
      onClear={handleClear}
      onTryAgain={handleTryAgain}
      error={error}
      extraInfo={extraInfo}
    />
  );
};

const FallbackRenderWithoutStore = ({ error }: Errors.FallbackProps): ReactElement => {
  const [consoleVersion, setConsoleVersion] = useState<string | undefined>();

  useEffect(() => {
    if (Session.Runtime.ENGINE !== "tauri") return;
    getVersion().then(setConsoleVersion).catch(console.error);
  }, []);

  const extraInfo: ExtraErrorInfo = {
    consoleVersion: consoleVersion ?? "unknown",
    coreVersion: "unknown",
  };

  return (
    <FallBackRenderContent
      onClear={Session.Persist.hardClearAndReload}
      error={error}
      extraInfo={extraInfo}
    />
  );
};

// Tauri-direct rather than Window.Controls: the store-less overlay catches failures
// from above the store, where that component's Drift selectors are unavailable.
const windowAction = (action: "close" | "minimize" | "maximize") => (): void => {
  if (Session.Runtime.ENGINE !== "tauri") return;
  getCurrentWindow()[action]().catch(console.error);
};

const handleClose = windowAction("close");
const handleMinimize = windowAction("minimize");
const handleMaximize = windowAction("maximize");

interface WindowControlsProps {
  os?: runtime.OS;
}

const WindowControls = ({ os }: WindowControlsProps): ReactElement | null => {
  if (Session.Runtime.ENGINE !== "tauri" || os !== "Windows") return null;
  return (
    <Shell.Islands justify="end">
      <Shell.Island className={CSS.BE("shell", "window-buttons")}>
        <Window.Buttons
          onClose={handleClose}
          onMinimize={handleMinimize}
          onMaximize={handleMaximize}
        />
      </Shell.Island>
    </Shell.Islands>
  );
};

interface FallbackRenderContentProps<
  ExtraInfo extends record.Unknown = record.Unknown,
> {
  error: Error;
  onTryAgain?: () => void;
  onClear: () => void;
  extraInfo?: ExtraInfo;
}

const applySystemTheme = (): void => {
  const mediaQuery = window.matchMedia("(prefers-color-scheme: dark)");
  const theme = mediaQuery.matches ? Theming.SYNNAX_DARK : Theming.SYNNAX_LIGHT;
  PCSS.applyVars(
    document.documentElement,
    Theming.toCSSVars(Theming.themeZ.parse(theme)),
  );
};

const reloadWindow = (): void => window.location.reload();

const closeWindow = (): void => {
  Session.Runtime.requestClose().catch(console.error);
};

const FallBackRenderContent = <ExtraInfo extends record.Unknown = record.Unknown>({
  onTryAgain,
  onClear,
  error,
  extraInfo,
}: FallbackRenderContentProps<ExtraInfo>): ReactElement => {
  const os = OS.use();
  useEffect(() => {
    try {
      applySystemTheme();
    } catch (e) {
      console.error(e);
    }
    if (Session.Runtime.ENGINE === "tauri")
      getCurrentWindow().show().catch(console.error);
  }, []);
  const resetErrorBoundary = (): void => {
    onTryAgain?.();
  };

  return (
    <Flex.Box
      y
      full
      empty
      background={1}
      data-tauri-drag-region
      className={CSS.B("error-overlay")}
    >
      <WindowControls os={os} />
      <Errors.Fallback
        error={error}
        resetErrorBoundary={resetErrorBoundary}
        extraInfo={extraInfo}
      >
        {Session.Runtime.isMainWindow() ? (
          <Flex.Box x>
            <Button.Button
              onClick={onClear}
              tooltip={`Clears all stored Console data and reloads the application.
                Use this only if a normal reload does not fix the issue.`}
              tooltipLocation="bottom"
            >
              Clear storage and reload Console
            </Button.Button>
            {onTryAgain != null && (
              <Button.Button variant="filled" onClick={onTryAgain}>
                Reload Console
              </Button.Button>
            )}
          </Flex.Box>
        ) : (
          // Only the main window can clear or revert the stored state.
          <Flex.Box x>
            <Button.Button onClick={closeWindow}>Close window</Button.Button>
            <Button.Button variant="filled" onClick={reloadWindow}>
              Reload Console
            </Button.Button>
          </Flex.Box>
        )}
      </Errors.Fallback>
    </Flex.Box>
  );
};

export const OverlayWithStore = (props: OverlayProps): ReactElement => (
  <Errors.Boundary {...props} FallbackComponent={FallbackRenderWithStore} />
);

export const OverlayWithoutStore = (props: OverlayProps): ReactElement => (
  <Errors.Boundary {...props} FallbackComponent={FallbackRenderWithoutStore} />
);
