// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { Window } from "@synnaxlabs/lyra/window";
import { type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/css";
import { Native } from "@/native";

const useFocused = (): boolean => {
  const [focused, setFocused] = useState(() => document.hasFocus());
  useEffect(() => {
    const handle = (): void => setFocused(document.hasFocus());
    window.addEventListener("focus", handle);
    window.addEventListener("blur", handle);
    return () => {
      window.removeEventListener("focus", handle);
      window.removeEventListener("blur", handle);
    };
  }, []);
  return focused;
};

/** The top of the window. macOS draws its own buttons over the page. */
export const TitleBar = (): ReactElement => {
  const { platform, closeWindow, minimizeWindow } = Native.useBridge();
  const focused = useFocused();
  const windows = platform === "windows";
  return (
    <Flex.Box
      x
      align="center"
      justify={windows ? "between" : "center"}
      className={CSS.cls(CSS.BE("window", "bar"), CSS.BEM("window", "bar", platform))}
      data-tauri-drag-region
    >
      <Text.Text level="small" weight={500} color={9} data-tauri-drag-region>
        Synnax Core
      </Text.Text>
      {windows && (
        <Window.Buttons
          disabled={["maximize"]}
          inactive={!focused}
          onMinimize={minimizeWindow}
          onClose={closeWindow}
        />
      )}
    </Flex.Box>
  );
};
