// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group } from "@/group";
import type { Lines } from "@/ni/device/where.gen";
import { project } from "@/project";

/** The typed lines of an NI device Where. */
export const LINES: Lines = {
  ...group.MEMBER_LINES,
  ...project.MEMBER_LINES,
  nested: (device, nested) => (device.chassis != null) === nested,
};
