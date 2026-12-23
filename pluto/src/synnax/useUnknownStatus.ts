// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";

import { useUnreachable } from "@/synnax/Provider";

export interface UnknownStatus extends Pick<status.Status, "variant" | "message"> {
  description: string;
}

/**
 * Returns the gray "Status unknown" that replaces the last status while the Core is out
 * of reach. Its description gives the last status. Returns null while the last status
 * holds, and when there is no last status.
 */
export const useUnknownStatus = (
  last: Pick<status.Status, "message"> | null | undefined,
): UnknownStatus | null => {
  const unreachable = useUnreachable();
  if (last == null || !unreachable) return null;
  const was = last.message === "" ? "" : ` The last status was "${last.message}".`;
  return {
    variant: "disabled",
    message: "Status unknown",
    description: `The Console cannot reach the Core.${was}`,
  };
};
