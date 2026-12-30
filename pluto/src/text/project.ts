// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";

const [Context, useContext] = context.create<project.Key | undefined>({
  defaultValue: undefined,
  displayName: "Text.ProjectContext",
});

/**
 * Gives the pickers below it the project of the document that they edit, so they list
 * the styles of that project.
 */
export const ProjectProvider = Context;

/** @returns the project of the document that a picker edits, if it has one. */
export const useProject = (): project.Key | undefined => useContext();
