// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ICD } from "@/feature/icd";
import { client, createICD } from "@/feature/icd/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";

describe("ICD.ContextMenu", () => {
  it("should act on the ICD from its key alone", async () => {
    const ic = await createICD();
    const onRename = vi.fn();
    await renderResourceMenu(<ICD.ContextMenu keys={[ic.key]} onRename={onRename} />, {
      client,
    });
    fireEvent.click(await screen.findByText("Rename"));
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ key: ic.key }));
    for (const item of ["Open", "Import", "Copy link", "Delete"])
      expect(screen.getByText(item)).toBeTruthy();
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
});
