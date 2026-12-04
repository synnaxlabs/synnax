// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, Synnax } from "@synnaxlabs/client";
import { id } from "@synnaxlabs/x";

import { Session } from "@/session";
import { createConsoleWrapper } from "@/testutil";

/** Creates a project with a name that is unique to the call. */
export const createProject = async (client: Synnax): Promise<project.Project> =>
  await client.projects.create({ name: `proj_${id.create().replace(/-/g, "_")}` });

/** The wrapper and store that {@link createProjectHarness} returns. */
export type ProjectHarness = Awaited<ReturnType<typeof createConsoleWrapper>>;

/** Builds a Console wrapper whose session has `activeProject` selected, if given. */
export const createProjectHarness = async (
  client: Synnax,
  activeProject?: project.Project,
): Promise<ProjectHarness> =>
  await createConsoleWrapper({
    client,
    preloadedState: {
      [Session.Project.SLICE_NAME]: {
        ...Session.Project.ZERO_SLICE_STATE,
        selected: activeProject?.key,
      },
    },
  });
