// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect } from "vitest";

import { Session } from "@/session";

/** A project slice with the given project set as the active (selected) project. */
export const createActiveState = (
  proj: project.Project,
): Session.Project.SliceState => ({
  ...Session.Project.ZERO_SLICE_STATE,
  selected: proj.key,
});

/**
 * Creates three records that share a prefix in their names: one in the project, one in
 * another project, and one that is global.
 * @returns the prefix.
 * @throws {Error} if the edited record has no project.
 */
export const createInEachScope = async (
  client: Synnax,
  own: project.Key | undefined,
  create: (name: string, project?: project.Key) => Promise<unknown>,
): Promise<string> => {
  if (own == null) throw new Error("the edited record is in no project");
  const other = await client.projects.create({ name: uniqueName("project") });
  const prefix = uniqueName("scoped");
  await create(`${prefix}_own`, own);
  await create(`${prefix}_other`, other.key);
  await create(`${prefix}_global`);
  return prefix;
};

const SCOPES = ["own", "other", "global"] as const;

/**
 * Searches the open picker for the records of {@link createInEachScope}. The picker of a
 * record in the project offers the one of the project and the global one, which it marks.
 * The picker of a global record offers the global one, with no mark.
 * @param edited - Where the edited record is. In the project when absent.
 */
export const expectScopedOptions = async (
  prefix: string,
  search: string,
  edited: "project" | "global" = "project",
): Promise<void> => {
  const field = await screen.findByPlaceholderText(search);
  const dialog = field.closest<HTMLElement>('[role="dialog"]');
  if (dialog == null) throw new Error(`no dialog holds the field "${search}"`);
  fireEvent.change(field, { target: { value: prefix } });
  await waitFor(() => {
    const options = within(within(dialog).getByRole("listbox"))
      .getAllByRole("option")
      .map((option) => ({
        scope: SCOPES.find((s) => option.textContent.includes(`${prefix}_${s}`)),
        isMarked: within(option).queryByText("Global") != null,
      }));
    if (edited === "global") {
      expect(options).toEqual([{ scope: "global", isMarked: false }]);
      return;
    }
    expect(options).toHaveLength(2);
    expect(options).toContainEqual({ scope: "own", isMarked: false });
    expect(options).toContainEqual({ scope: "global", isMarked: true });
  });
};
