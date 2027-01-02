// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  type group,
  project,
  type Synnax,
} from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";

import { FOLDERS } from "@/platform/channel/folders";
import { findDialogTriggerByText, MONACO_TIMEOUT } from "@/testutil";

/**
 * Caches the list of folders that a chooser reads. Nobody watches it, so it misses each
 * change after it, as the list of a chooser that closed a while ago does.
 */
export const cacheFolders = async (client: Synnax): Promise<void> => {
  await client.groups.watch({ where: FOLDERS }).retrieve();
};

/** Creates a calculated channel that holds a constant. */
export const createTestCalculatedChannel = async (
  client: Synnax,
): Promise<channel.Channel> => {
  const { output } = await client.calculations.create({
    name: uniqueName("calc"),
    expression: "return 1",
  });
  return await client.channels.retrieve(output);
};

/**
 * Returns the handle that the Core makes of the name of a new channel: lowercase, with
 * one underscore for each stretch of other characters. Takes no reserved word.
 */
export const handleOf = (name: string): string =>
  name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^_|_$/g, "");

/** Searches the open chooser for the text. */
export const searchChooser = async (term: string): Promise<void> => {
  const input = await screen.findByPlaceholderText("Search channels...");
  fireEvent.change(input, { target: { value: term } });
};

/** Searches the open chooser for the channel with the name, and checks it. */
export const chooseChannel = async (name: string): Promise<void> => {
  await searchChooser(name);
  fireEvent.click(await screen.findByRole("checkbox", { name: `Select ${name}` }));
};

/** Creates two channels that an expression can read. */
export const createInputs = async (
  client: Synnax,
): Promise<[channel.Channel, channel.Channel]> => {
  const create = async (name: string): Promise<channel.Channel> =>
    await client.channels.create({
      // The name is the handle too, so a spec can type it in an expression.
      name: uniqueName(name).toLowerCase(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
  return await Promise.all([create("first"), create("second")]);
};

export interface Stand {
  project: project.Project;
  folder: group.Group;
  input: channel.Channel;
}

/** Creates a project with a channel folder that holds a channel called name. */
export const createStand = async (
  client: Synnax,
  folderName: string,
  name: string,
): Promise<Stand> => {
  const stand = await client.projects.create({ name: uniqueName("project") });
  const folder = await client.groups.create({
    name: folderName,
    scope: "channel",
    parent: project.resourceID(stand.key),
  });
  const input = await client.channels.create({
    name,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: folder.key,
  });
  return { project: stand, folder, input };
};

/** @returns the text layer of the expression editor, once Monaco draws it. */
export const findExpressionEditor = async (): Promise<HTMLElement> =>
  await waitFor(
    () => {
      const editor = document.querySelector<HTMLElement>(".pluto-editor .view-lines");
      if (editor == null) throw new Error("expression editor not found");
      return editor;
    },
    { timeout: MONACO_TIMEOUT },
  );

/** Replaces from, at the end of the expression, with to. */
export const replaceAtEnd = async (from: string, to: string): Promise<void> => {
  // jsdom specs import this file too, and vitest/browser loads only in a browser.
  const { userEvent } = await import("vitest/browser");
  await userEvent.click(await findExpressionEditor());
  await userEvent.keyboard("{End}");
  for (const _ of from) await userEvent.keyboard("{Backspace}");
  await userEvent.keyboard(to);
};

/**
 * Opens the picker of the primary input that shows the text. The picker suspends while
 * it reads a new query, so the click runs in an awaited act.
 */
export const openPrimary = async (shown: string): Promise<HTMLElement> => {
  const trigger = await findDialogTriggerByText(shown);
  await act(async () => fireEvent.click(trigger));
  return await screen.findByPlaceholderText("Search channels...");
};

/** Waits for the options of the open picker with the name. */
export const findPrimaryOptions = async (name: string): Promise<HTMLElement[]> =>
  await screen.findAllByRole(
    "option",
    { name: new RegExp(name) },
    { timeout: MONACO_TIMEOUT },
  );

/** Picks the option with the name in the picker that shows the text. */
export const pickPrimary = async (shown: string, name: string): Promise<void> => {
  await openPrimary(shown);
  const [option] = await findPrimaryOptions(name);
  await act(async () => fireEvent.click(option));
  await findDialogTriggerByText(name);
};

/**
 * Returns the decoded URI of the document of the expression editor, which Monaco writes
 * on the DOM node of the editor. Throws when no editor holds a document.
 */
export const getExpressionEditorURI = (): string => {
  const uri = document
    .querySelector(".pluto-editor [data-uri]")
    ?.getAttribute("data-uri");
  if (uri == null) throw new Error("expression editor not found");
  return decodeURIComponent(uri);
};
