// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { RoleClients } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ICD } from "@/feature/icd";
import { client, createICD } from "@/feature/icd/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";

const CORE = createCore("test");

const roles = new RoleClients(client);

describe("ICD.ContextMenu", () => {
  it("should act on the ICD from its key alone", async () => {
    const ic = await createICD();
    const onRename = vi.fn();
    await renderResourceMenu(<ICD.ContextMenu keys={[ic.key]} onRename={onRename} />, {
      client,
    });
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: ic.key }));
    for (const item of [
      "Change handle",
      "Open",
      "Import",
      "Copy link",
      "Copy as JSON",
      "Delete",
    ])
      expect(screen.getByText(item)).toBeTruthy();
  });

  it("should copy the ICD as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const ic = await createICD();
    await renderResourceMenu(<ICD.ContextMenu keys={[ic.key]} />, { client });
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(writeText.mock.calls[0][0])).toMatchObject({
      key: ic.key,
      name: ic.name,
    });
  });

  it("should copy a link to the ICD", async () => {
    const writeText = stubClipboardWriteText();
    const ic = await createICD();
    await renderResourceMenu(<ICD.ContextMenu keys={[ic.key]} />, {
      client,
      preloadedState: createCoreState([CORE], CORE.key),
    });
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        expect.stringContaining(`?type=icd&key=${ic.key}`),
      ),
    );
  });

  it("should leave out Copy as JSON for several ICDs", async () => {
    const keys = [(await createICD()).key, (await createICD()).key];
    await renderResourceMenu(<ICD.ContextMenu keys={keys} />, { client });
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Copy as JSON")).toBeNull();
  });

  it("should leave out Open when the surface replaces it", async () => {
    const ic = await createICD();
    await renderResourceMenu(
      <ICD.ContextMenu keys={[ic.key]} onRename={() => {}} replacedItems={["open"]} />,
      { client },
    );
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Open")).toBeNull();
  });

  it("should withhold Rename and Change handle from a viewer", async () => {
    const ic = await createICD();
    await renderResourceMenu(<ICD.ContextMenu keys={[ic.key]} onRename={() => {}} />, {
      client: await roles.get("Viewer"),
    });
    expect(await screen.findByText("Copy link")).toBeTruthy();
    expect(screen.queryByText("Rename")).toBeNull();
    expect(screen.queryByText("Change handle")).toBeNull();
  });
});
