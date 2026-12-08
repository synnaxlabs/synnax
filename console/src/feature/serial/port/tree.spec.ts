// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("Serial port tree item", async () => {
  const rack = await createPortRack(client);
  const renderPortTree = async (): Promise<serial.port.Port> => {
    const port = await createPort(client, rack.key);
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.serial.ports,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("serial_port"),
          ),
        ]),
        ...Serial.Port.TREE_ITEMS,
      },
    });
    return port;
  };

  it("should list the port on the rack", async () => {
    const { name } = await renderPortTree();
    expect(await findTreeRow(name)).not.toBeNull();
  });

  it("should show a rename from another client", async () => {
    const port = await renderPortTree();
    await findTreeRow(port.name);
    const renamed = uniqueName("renamed");
    await createTestClient().serial.ports.dispatch(
      port.key,
      serial.port.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should preview a dragged port with its type name", () => {
    render(
      Serial.Port.TREE_ITEMS.serial_port.haulPreview({
        resource: createResource(serial.port.resourceID(uuid.create()), "Port A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Port A")).toBeTruthy();
    expect(screen.getByText("Serial port")).toBeTruthy();
  });

  it("should list a port in its group", async () => {
    const g = await client.groups.create({
      parent: { type: "rack", key: String(rack.key) },
      name: uniqueName("group"),
    });
    const port = await createPort(client, rack.key);
    await client.serial.ports.dispatch(
      port.key,
      serial.port.set({ path: ["group"], value: g.key }),
    );
    const children = Serial.Port.GROUP_MEMBER.children(client, g.key);
    const { resources } = await children.retrieve();
    expect(resources.map(({ name }) => name)).toEqual([port.name]);
  });
});

describe("Serial port tree context menu", () => {
  it("should copy the port as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const rack = await createPortRack(client);
    const record = await createPort(client, rack.key);
    const { ContextMenu } = Serial.Port.TREE_ITEMS.serial_port;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(serial.port.resourceID(record.key), record.name)],
    });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(String(writeText.mock.calls[0][0]))).toMatchObject({
      key: record.key,
      name: record.name,
    });
  });
});
