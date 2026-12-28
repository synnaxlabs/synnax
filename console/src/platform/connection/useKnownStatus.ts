// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";

/**
 * Returns the status, or a "Status unknown" one while the Console cannot reach the
 * Core. Use it for the state of something that can change during an outage, such as a
 * task. A disabled status, such as "Task not deployed", holds during an outage, and a
 * short drop that reconnects keeps the status.
 */
export const useKnownStatus = <S extends status.Status | undefined>(
  last: S,
): S | status.Status => {
  const unreachable = Synnax.useUnreachable();
  if (last == null || last.variant === "disabled" || !unreachable) return last;
  const was = last.message === "" ? "" : ` The last status was "${last.message}".`;
  return status.create({
    name: last.name,
    variant: "disabled",
    message: "Status unknown",
    description: `The Console cannot reach the Core.${was}`,
    time: last.time,
  });
};
