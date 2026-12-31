// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";

import { FOLDERS } from "@/platform/channel/folders";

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

/** Returns the handle that the Core makes of the name of a new channel. */
export const handleOf = (name: string): string =>
  channel.escapeInvalidName(name).toLowerCase();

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
