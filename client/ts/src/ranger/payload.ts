// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import type { Key } from "@/ranger/types.gen";

/** Zod schema for {@link Name}. A range name cannot be empty. */
export const nameZ = z.string().min(1);
/** A range's display name. */
export type Name = z.infer<typeof nameZ>;
/** One or many ranges, named by key or by name. */
export type Params = Key | Name | Key[] | Name[];
