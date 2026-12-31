// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

export * from "@/spatial/types.gen";

export const numberCouple = z.tuple([z.number(), z.number()]);
export type NumberCouple<T extends number | bigint = number> = [T, T];
