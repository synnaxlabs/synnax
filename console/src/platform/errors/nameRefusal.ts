// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";

/**
 * @returns the sentence to show for a name that the Core refused, or null when the
 * error is about something else. The path of the error can start with the place of the
 * record in the request.
 */
export const nameRefusal = (error: unknown): string | null =>
  PathError.matchExact(error) && error.path.at(-1) === "name"
    ? Flux.refusalText("name", error.error.message)
    : null;
