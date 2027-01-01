// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Lines } from "@/replication/where.gen";
import { resource } from "@/resource";

/** The typed lines of a replication rule Where. */
export const LINES: Lines = {
  links: ({ link }, links) => links.includes(link),
  targets: ({ target }, targets) =>
    target != null && targets.some((t) => resource.idsEqual(t, target)),
  hasTarget: ({ target }, has) => (target != null) === has,
};
