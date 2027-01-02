// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Scheme } from "./scheme";

/**
 * Returns the one color scheme of the site, or undefined on a site that follows the
 * reader.
 */
export const fixed = (): Scheme | undefined => import.meta.env.COLOR_SCHEME;
