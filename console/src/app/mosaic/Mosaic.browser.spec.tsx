// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type panel, project, type resource } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { screen, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Mosaic } from "@/app/mosaic";
import {
  createJSONFile,
  fakeFileEntry,
  FileDragSource,
  fireFileDrop,
  startFileDrag,
} from "@/platform/fs/testutil";
import { confirmImport } from "@/platform/import/testutil";
import { Modals } from "@/platform/modals";
import { Panel } from "@/platform/panel";
import {
  createPanelWrapper,
  createServerPanel,
  getMosaicLeaf,
  primePanel,
} from "@/platform/panel/testutil";
import { Tree } from "@/platform/tree";
import { awaitGranted, renderSuspended } from "@/testutil";

const client = createTestClient();

const SeedContent: Panel.Content = () => <Text.Text>seed content</Text.Text>;
const SeedName: Panel.TabName = () => <Text.Text>seed</Text.Text>;
const SeedIcon: Panel.TabIcon = () => <Icon.Visualize />;
const SEED: Panel.Tab = {
  title: "Seed",
  Content: SeedContent,
  Name: SeedName,
  Icon: SeedIcon,
};

// The drop opens a resource tab for the log the Core creates, so the registry has to
// render one.
const REGISTRY: Panel.Tabs = { seed: SEED, log: SEED };

const resourceIDs = (node: panel.Node): resource.ID[] =>
  node.variant === "leaf"
    ? node.tabs.flatMap((tab) => (tab.variant === "resource" ? [tab.resource] : []))
    : [...resourceIDs(node.first), ...resourceIDs(node.last)];

describe("Mosaic file drop", () => {
  it("imports a JSON file dropped on the mosaic", async () => {
    const proj = await client.projects.create({
      name: uniqueName("project"),
    });
    const existing = await createServerPanel(
      client,
      {
        variant: "leaf",
        tabs: [{ variant: "view", key: uuid.create(), type: "seed" }],
      },
      proj.key,
    );
    const { wrapper: Console } = await createPanelWrapper({
      client,
      panelKey: existing.key,
      project: proj.key,
    });
    await awaitGranted(client, project.resourceID(proj.key), "update");
    await primePanel(Console, existing.key);
    // The Console draws its modals under the tree provider of its root, which the
    // change dialog reads.
    const Harness = ({ children }: PropsWithChildren): ReactElement => (
      <Console>
        <Tree.Provider items={{}}>
          <Panel.RendererContext value={REGISTRY}>
            <Haul.Provider>{children}</Haul.Provider>
          </Panel.RendererContext>
          <Modals.Stack />
        </Tree.Provider>
      </Console>
    );
    await renderSuspended(
      <>
        <FileDragSource />
        <Mosaic.Mosaic />
      </>,
      { wrapper: Harness },
    );
    await screen.findByText("seed content");
    startFileDrag();
    // A legacy Console log state: the Core names the log it creates after the file. It
    // names its channels by key, so its import shows the change dialog.
    fireFileDrop(getMosaicLeaf(), [
      fakeFileEntry(
        createJSONFile("Mosaic Drop.json", {
          version: "0.0.0",
          channels: [1, 2, 3],
          remoteCreated: false,
        }),
      ),
    ]);
    await confirmImport("Mosaic Drop.json");
    await waitFor(
      async () => {
        const { root } = await client.panels.retrieve(existing.key);
        const [resource] = resourceIDs(root);
        assertDefined(resource, "the drop opened no resource tab");
        const created = await client.logs.retrieve({ key: resource.key });
        expect(created.name).toBe("Mosaic Drop");
      },
      { timeout: 5000 },
    );
  });
});
