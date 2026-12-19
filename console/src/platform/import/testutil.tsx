// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, Synnax } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect } from "vitest";

import { use } from "@/platform/import/import";
import { findLastButton, renderModalOpener } from "@/platform/modals/testutil";
import { CaptureStatuses, fakePickedFile, interceptFilePicker } from "@/testutil";

/** A file to pick: its name and its text. */
export interface PickedFile {
  name: string;
  text: string;
}

/**
 * Picks files through the import of the project proj, and returns a reader of the
 * statuses that the import adds.
 */
export const pickFiles = async (
  client: Synnax,
  proj: project.Project,
  files: PickedFile[],
): Promise<() => Status.NotificationSpec[]> => {
  let statuses: Status.NotificationSpec[] = [];
  const picker = interceptFilePicker();
  await renderModalOpener(use, [proj.key], {
    client,
    preloadedState: { project: { version: 0, selected: proj.key } },
    extra: <CaptureStatuses onStatuses={(s) => (statuses = s)} />,
  });
  await waitFor(() => expect(picker.lastInput()).toBeDefined());
  picker.selectFiles(files.map(({ name, text }) => fakePickedFile(name, text)));
  return () => statuses;
};

/** Waits until Import takes a click, once the plan of the last pick arrives. */
export const waitForImport = async (): Promise<void> =>
  await waitFor(() =>
    expect(findLastButton("Import").getAttribute("aria-disabled")).toBeNull(),
  );

/**
 * Waits for the shown change dialog of the import of the file name, until Import takes
 * a click. It finds the title by role, because a closed dialog keeps its text.
 */
export const findImportDialog = async (name: string): Promise<void> => {
  await screen.findByRole("heading", { name: `Import ${name}` });
  await waitForImport();
};

/**
 * Waits for the change dialog of the file name to say that its plan failed, and
 * returns the dialog. It does not wait for the modal to draw, which takes two frames
 * after the failure shows, so a page that stalls in between does not fail the wait.
 * The dialog can still be unseen, and a role query skips an unseen element, so query
 * its content by text.
 */
export const findPlanFailure = async (name: string): Promise<HTMLElement> => {
  const dialog = await screen.findByRole("dialog", { hidden: true });
  await within(dialog).findByText(`Failed to import ${name}`);
  return dialog;
};

/** Presses Import in the change dialog of the file name, and waits for it to close. */
export const confirmImport = async (name: string): Promise<void> => {
  await findImportDialog(name);
  fireEvent.click(findLastButton("Import"));
  await waitFor(() =>
    expect(screen.queryByRole("heading", { name: `Import ${name}` })).toBeNull(),
  );
};
