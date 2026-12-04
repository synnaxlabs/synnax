// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Menu as PMenu } from "@synnaxlabs/lyra/menu";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { TimeStamp } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, type Mock } from "vitest";

import { Tree } from "@/platform/tree";
import { createResource } from "@/platform/tree/testutil";
import { createConsoleWrapper, renderSuspended, renderWithConsole } from "@/testutil";

const client = createTestClient();

const createItem = (target: Tree.Resource, properties: unknown): ReactElement => (
  <PMenu.Menu>
    <Tree.CopyPropertiesContextMenuItem
      resource={target}
      retrieve={async () => await Promise.resolve(properties)}
    />
  </PMenu.Menu>
);

const renderCopyItem = async (
  target: Tree.Resource,
  properties: unknown = {},
): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client });
  await renderSuspended(createItem(target, properties), { wrapper });
};

describe("CopyPropertiesContextMenuItem", () => {
  const ch = createResource(resource.idZ.parse("channel:1"), "my_channel");
  const properties = { rate: 25, virtual: false };
  let writeText: Mock;

  beforeEach(() => {
    writeText = stubClipboardWriteText();
  });

  it("should copy the retrieved properties as JSON when clicked", async () => {
    await renderCopyItem(ch, properties);
    fireEvent.click(await screen.findByText("Copy properties"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(JSON.stringify(properties)),
    );
  });

  it("should copy properties that hold a timestamp", async () => {
    const rack = createResource(resource.idZ.parse("rack:65537"), "my_rack");
    await renderCopyItem(rack, { key: 65537, status: { time: new TimeStamp(1000n) } });
    fireEvent.click(await screen.findByText("Copy properties"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith('{"key":65537,"status":{"time":"1000"}}'),
    );
  });

  it("should render nothing without a Core to retrieve from", async () => {
    await renderWithConsole(createItem(ch, properties));
    expect(screen.queryByText("Copy properties")).toBeNull();
  });
});
