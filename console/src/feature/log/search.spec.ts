// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, log } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { DataType } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Log } from "@/feature/log";
import { CSS } from "@/platform/css";
import { describeOpenTab, describePath, renderPane } from "@/platform/search/testutil";
import { createResource } from "@/platform/tree/testutil";

describeOpenTab({
  type: "log",
  noun: "log",
  resourceID: log.resourceID,
  listItems: Log.SEARCH_LIST_ITEMS,
});

describePath({
  type: "log",
  resourceID: log.resourceID,
  listItems: Log.SEARCH_LIST_ITEMS,
  create: async (client, args, project) =>
    await client.logs.create({ ...args, project }),
});

describe("log/search", () => {
  describe("Pane", () => {
    it("should show each channel in its own color", async () => {
      const client = createTestClient();
      const createChannel = async (): Promise<channel.Channel> =>
        await client.channels.create({
          name: uniqueName("ch"),
          dataType: DataType.FLOAT32,
          virtual: true,
        });
      const [red, plain, blue] = [
        await createChannel(),
        await createChannel(),
        await createChannel(),
      ];
      const created = await client.logs.create({
        project: await createPanelProject(client),
        name: uniqueName("log"),
        channels: [
          log.channelEntryZ.parse({
            channel: blue.key,
            color: { type: "fixed", value: "#0f62fe" },
          }),
          log.channelEntryZ.parse({ channel: plain.key }),
          log.channelEntryZ.parse({
            channel: red.key,
            color: { type: "fixed", value: "#dc136c" },
          }),
        ],
      });
      await renderPane({
        client,
        listItem: Log.SEARCH_LIST_ITEMS.log,
        item: createResource(log.resourceID(created.key), created.name),
      });
      const colorOf = (name: string): string | undefined =>
        screen
          .getByText(name)
          .closest(`.${CSS.BE("palette", "entry")}`)
          ?.querySelector<HTMLElement>(".lyra-color-swatch")
          ?.style.getPropertyValue("--pluto-swatch-color");
      await waitFor(() => {
        expect(colorOf(red.name)).toBe("#dc136c");
        expect(colorOf(plain.name)).toBeUndefined();
        expect(colorOf(blue.name)).toBe("#0f62fe");
      });
    });
  });
});
