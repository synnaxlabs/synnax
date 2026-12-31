// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ROUTES } from "@/util/pages";

/**
 * The published pages that the site of each older version lacks, by the origin of the
 * site: routes with a space between them. A site whose pages are unknown has no entry.
 */
export const MISSING: Record<string, string> = Object.fromEntries(
  Object.entries(__DOCS_OLDER_ROUTES__).map(([origin, routes]) => [
    origin,
    ROUTES.filter((route) => !routes.includes(route)).join(" "),
  ]),
);
