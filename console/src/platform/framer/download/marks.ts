// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Marks } from "@/platform/framer/time/marks";

export const MARKS: Marks = {
  chosen: { color: "var(--pluto-primary-z)", name: "In the file" },
  rest: { color: "var(--pluto-gray-l7)", name: "Not in the file" },
};
