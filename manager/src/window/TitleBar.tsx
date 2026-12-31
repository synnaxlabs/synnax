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
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Native } from "@/native";

/**
 * The top of the window on macOS, which draws its buttons over the page. Windows draws
 * all of its title bar itself.
 */
export const TitleBar = (): ReactElement | null => {
  const { platform } = Native.useBridge();
  if (platform === "windows") return null;
  return (
    <Flex.Box
      x
      align="center"
      justify="center"
      className={CSS.BE("window", "bar")}
      data-tauri-drag-region
    >
      <Text.Text level="small" weight={500} color={9} data-tauri-drag-region>
        Synnax Core Manager
      </Text.Text>
    </Flex.Box>
  );
};
