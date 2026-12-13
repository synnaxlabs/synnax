// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ParsePayload, util } from "zod/v4/core";

/**
 * @returns false for the empty string, and for a value that failed its type check. Pass
 * it as the `when` of a required string's other checks, so that an empty string reports
 * only that it is required.
 */
export const filled = (payload: ParsePayload): boolean =>
  payload.value !== "" && !util.aborted(payload);
