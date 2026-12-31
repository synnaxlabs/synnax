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
 * isKey says whether `key` has the shape of a UUID key. Postgres refuses to compare a
 * uuid column with any other text, so a read checks a key from a URL first.
 */
export const isKey = (key: string): boolean => z.uuid().safeParse(key).success;
