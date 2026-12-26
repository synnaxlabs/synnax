// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth } from "@synnaxlabs/client";

/** Tells a person how long a new password must be. */
export const RULE = "Use 15 to 256 characters";

/**
 * Says why the Core would refuse a new password. Returns undefined for a password the
 * Core accepts, and for an empty one, which nobody typed yet.
 */
export const findProblem = (password: string): string | undefined =>
  password === ""
    ? undefined
    : auth.password.plaintextZ.safeParse({ password }).error?.issues[0].message;
