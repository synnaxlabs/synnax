// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/window/Window.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";

/** The window of the tool. */
export const Window = (): ReactElement => {
  const core = Native.useCore();
  const { variant, title, reason } = Core.describe(core);
  return (
    <Flex.Box y empty className={CSS.B("window")}>
      <Flex.Box
        x
        align="center"
        justify="center"
        className={CSS.BE("window", "bar")}
        data-tauri-drag-region
      >
        <Text.Text level="small" weight={500} color={9}>
          Synnax Core
        </Text.Text>
      </Flex.Box>
      <Flex.Box y grow align="center" gap="huge" className={CSS.BE("window", "hero")}>
        <Logo.Logo className={CSS.BE("window", "logo")} />
        <Status.Summary
          level="h5"
          variant={variant}
          message={title}
          description={reason.length > 0 ? reason : core.host}
        />
      </Flex.Box>
    </Flex.Box>
  );
};
