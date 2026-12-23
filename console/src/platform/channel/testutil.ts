// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, type Synnax } from "@synnaxlabs/client";
import { createOldChannels } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";

/** Creates a real timestamp index channel on the connected Core. */
const createTestIndexChannel = async (client: Synnax): Promise<channel.Channel> =>
  (
    await createOldChannels(client, [
      {
        name: uniqueName("idx"),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
        leaseholder: 1,
      },
    ])
  )[0];

export interface TestIndexedPair {
  index: channel.Channel;
  data: channel.Channel;
}

/** Creates an index channel and a float64 data channel indexed by it. */
export const createTestIndexedPair = async (
  client: Synnax,
): Promise<TestIndexedPair> => {
  const index = await createTestIndexChannel(client);
  const [data] = await createOldChannels(client, [
    {
      name: uniqueName("data"),
      dataType: DataType.FLOAT64,
      index: index.key,
      leaseholder: 1,
    },
  ]);
  return { index, data };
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
