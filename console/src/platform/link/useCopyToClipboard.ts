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

import { Address } from "@/platform/address";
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
    const fail = (description: string): void =>
      addStatus({
        variant: "error",
        name,
        message: "Failed to copy link",
        description,
      });
    if (core == null) return fail("Connect to a Core, then copy the link again.");
    // The Core list can hold a Core whose host is not valid, since it never connected.
    if (!URL.canParse(Address.toURL(core)))
      return fail("The address of the Core is not valid. Edit the Core to correct it.");
    const localOnly = Address.localOnlyReason(core.host);
    const warning =
      localOnly == null
        ? ""
        : `${localOnly}. To share links, connect to the Core with an address that others can reach.`;
    return copy(create(core, resourceID), "link", name, warning);
  };
};
