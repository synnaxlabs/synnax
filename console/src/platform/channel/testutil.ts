// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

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
