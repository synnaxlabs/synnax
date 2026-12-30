// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";

import type { Address } from "@/platform/address";
import { Clipboard } from "@/platform/clipboard";
import { create } from "@/platform/link/types";

export interface CopyToClipboardParams {
  /** The Core that serves the page the link opens. */
  core?: Address.Core;
  name: string;
  resourceID?: resource.ID;
}

export interface CopyToClipboard {
  (params: CopyToClipboardParams): void;
}

export const useCopyToClipboard = (): CopyToClipboard => {
  const copy = Clipboard.useCopy();
  const addStatus = Status.useAdder();
  return ({ core, name, resourceID }) => {
    if (core == null) {
      addStatus({
        variant: "error",
        name,
        message: "Failed to copy link",
        description: "Connect to a Core, then copy the link again.",
      });
      return;
    }
    return copy(create(core, resourceID), "link", name);
  };
};
