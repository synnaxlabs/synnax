// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Arc } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { type RenderResult, waitFor } from "@testing-library/react";
import { Suspense } from "react";
import { describe, expect, it } from "vitest";

import { Path } from "@/feature/arc/editor/path";
import { createConsoleWrapper, renderSuspended } from "@/testutil";

const client = createTestClient();

const createFolder = async (parent: arc.folder.Key): Promise<arc.folder.Folder> =>
  await client.arcs.folders.create({ parent, name: uniqueName("folder") });

const createArc = async (): Promise<arc.Arc> =>
  await client.arcs.create({
    name: uniqueName("arc"),
    type: "automation",
    source: { mode: "text" },
  });

const moveArc = async (a: arc.Arc, to: arc.folder.Key): Promise<void> =>
  await client.arcs.folders.move(arc.folder.resourceID(to), arc.resourceID(a.key));

const renderPath = async (key: arc.Key): Promise<RenderResult> => {
  const { wrapper } = await createConsoleWrapper({ client });
  return await renderSuspended(
    <Suspense fallback={null}>
      <Arc.Suspended arcKey={key}>
        <Path.Path />
      </Arc.Suspended>
    </Suspense>,
    { wrapper },
  );
};

/** The names of the breadcrumb, then the path of handles under it. */
const linesOf = (container: HTMLElement): (string | null | undefined)[] =>
  [".lyra-breadcrumb", ".console-handle-path__text"].map(
    (c) => container.querySelector(c)?.textContent,
  );

describe("Path", () => {
  it("should show the folders below the root, then the Arc, over the path", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const mid = await createFolder(root.key);
    const leaf = await createFolder(mid.key);
    const a = await createArc();
    await moveArc(a, leaf.key);
    const { container } = await renderPath(a.key);
    await waitFor(() =>
      expect(linesOf(container)).toEqual([
        `${mid.name}${leaf.name}${a.name}`,
        `${mid.handle}.${leaf.handle}.${a.handle}`,
      ]),
    );
  });

  it("should show only the name and the handle of an Arc in the root", async () => {
    const a = await createArc();
    const { container } = await renderPath(a.key);
    await waitFor(() => expect(linesOf(container)).toEqual([a.name, a.handle]));
  });

  it("should follow a rename of a folder above the Arc", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const folder = await createFolder(root.key);
    const a = await createArc();
    await moveArc(a, folder.key);
    const { container } = await renderPath(a.key);
    await waitFor(() =>
      expect(linesOf(container)).toEqual([
        `${folder.name}${a.name}`,
        `${folder.handle}.${a.handle}`,
      ]),
    );
    const name = uniqueName("renamed");
    await client.arcs.folders.rename(folder.key, name);
    await waitFor(async () => {
      const { handle } = await client.arcs.folders.retrieve({ key: folder.key });
      expect(handle).not.toBe(folder.handle);
      expect(linesOf(container)).toEqual([`${name}${a.name}`, `${handle}.${a.handle}`]);
    });
  });

  it("should follow a move of the Arc", async () => {
    const root = await client.arcs.folders.retrieveRoot();
    const from = await createFolder(root.key);
    const to = await createFolder(root.key);
    const a = await createArc();
    await moveArc(a, from.key);
    const { container } = await renderPath(a.key);
    await waitFor(() =>
      expect(linesOf(container)).toEqual([
        `${from.name}${a.name}`,
        `${from.handle}.${a.handle}`,
      ]),
    );
    await moveArc(a, to.key);
    await waitFor(() =>
      expect(linesOf(container)).toEqual([
        `${to.name}${a.name}`,
        `${to.handle}.${a.handle}`,
      ]),
    );
  });
});
