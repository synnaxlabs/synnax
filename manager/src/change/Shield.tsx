// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import { Native } from "@/native";

/**
 * Marks a control that opens the question of Windows for an administrator, as Windows
 * asks of each program. macOS has no such mark.
 */
export const Shield = (): ReactElement | null => {
  const { platform } = Native.useBridge();
  if (platform !== "windows") return null;
  return <Icon.Access aria-label="Needs an administrator" />;
};
