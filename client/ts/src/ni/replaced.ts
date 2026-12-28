// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

/**
 * Creates the schema of a key that releases up to 0.62 took. A config that still sets
 * it fails instead of quietly taking a default.
 * @param key - The key that is gone.
 * @param use - What to set in its place.
 */
export const createReplacedZ = (key: string, use: string) =>
  z.never({ error: `${key} was replaced by ${use}` }).optional();
