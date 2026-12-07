// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, render, type RenderResult } from "@testing-library/react";
import type { ReactElement } from "react";

import { Command } from "@/app/command";
import { Tree } from "@/app/tree";
import {
  type ConsolePreloadedState,
  createConsoleWrapper,
  withSelectedProject,
} from "@/testutil";

export const client = createTestClient();

const ACTIVE_PROJECT = await client.projects.create({
  name: "Ops",
});

// withActiveProject seeds an active project, which the top bars require to render (in
// production they mount inside the project guard).
export const withActiveProject = (
  state: ConsolePreloadedState = {},
): ConsolePreloadedState => withSelectedProject(ACTIVE_PROJECT.key, state);

// renderBar mounts ui against a real client so access-gated nav items and the user/
// connection badges resolve through the production query path, and returns the render
// result plus the Redux store for asserting dispatched navigation actions. The keys are
// the Console's own. The app tree items wrap ui, as they wrap the nav drawers in
// production.
//
// React holds a commit's passive effects while a sibling subtree is suspended, and the
// panel selector suspends. A synchronous mount returns before they flush, so no bar
// item's effects run. Browsers pump the scheduler on their own; a test has to.
export const renderBar = async (
  ui: ReactElement,
  preloadedState?: ConsolePreloadedState,
  as: Synnax = client,
) => {
  const { wrapper, store } = await createConsoleWrapper({
    client: as,
    preloadedState,
    bindings: Command.BINDINGS,
  });
  let rendered!: RenderResult;
  await act(async () => {
    rendered = render(<Tree.Context>{ui}</Tree.Context>, { wrapper });
  });
  return { ...rendered, store };
};
