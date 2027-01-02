// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { arc, type framer, type status, type Synnax, task } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Arc } from "@/platform/arc";
import { createArcBeforeUnits } from "@/platform/arc/testutil";
import { awaitCommand, reportTaskRunning } from "@/platform/task/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const renderMenu = async (a: arc.Arc, as: Synnax = client): Promise<void> => {
  await renderResourceMenu(<Arc.ContextMenu keys={[a.key]} onRename={() => {}} />, {
    client: as,
  });
};

/** Opens a stream of the commands that tasks get, until the spec ends. */
const openCommands = async (): Promise<framer.Streamer> => {
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  onTestFinished(() => streamer.close());
  return streamer;
};

const openDialog = async (a: arc.Arc): Promise<HTMLElement> => {
  await renderMenu(a);
  fireEvent.click(await screen.findByText("Redeploy"));
  return await screen.findByRole("dialog");
};

const ignores = async (a: arc.Arc): Promise<boolean> =>
  arc.ignoresUnits(await createTestClient().arcs.retrieve(a.key));

describe("Arc.useRedeploy", () => {
  it("should list the numbers that change, then deploy with the units", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk);
    const streamer = await openCommands();
    const dialog = within(await openDialog(a));
    expect(dialog.getByText("Line 1: 50psi is 3.44738 bar")).toBeTruthy();
    expect(dialog.queryByText("Redeploy, keep numbers")).toBeNull();
    fireEvent.click(dialog.getByRole("button", { name: /^Redeploy/ }));
    expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
    expect(await ignores(a)).toBe(false);
  });

  it("should keep the numbers of an automation that also has edits", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk, "stale");
    const streamer = await openCommands();
    const dialog = within(await openDialog(a));
    fireEvent.click(dialog.getByText("Redeploy, keep numbers"));
    expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
    expect(await ignores(a)).toBe(true);
  });

  it("should ask nothing when the units change no number", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk);
    const as = createTestClient();
    vi.spyOn(as.arcs, "retrieveAffectedPrograms").mockResolvedValue({
      programs: [],
      hidden: 0,
      unitMoves: [],
      takes: [],
    });
    const streamer = await openCommands();
    await renderMenu(a, as);
    fireEvent.click(await screen.findByText("Redeploy"));
    expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
    expect(await ignores(a)).toBe(false);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("should not deploy with units that the program does not compile with", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits("K");
    await reportTaskRunning(client, tsk);
    const dialog = within(await openDialog(a));
    expect(dialog.getByText(/^Line 1: .*incompatible dimensions/)).toBeTruthy();
    expect(dialog.getByRole("button", { name: /^Redeploy/ })).toBeDisabled();
  });

  it("should change nothing on Cancel", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk);
    const dialog = within(await openDialog(a));
    fireEvent.click(dialog.getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await ignores(a)).toBe(true);
    expect(
      (await client.tasks.retrieve({ key: tsk.key, includeStatus: true })).status
        ?.variant,
    ).toBe<status.Variant>("success");
  });

  it("should not offer the units to an operator, who cannot edit the Arc", async () => {
    const { arc: a, task: tsk } = await createArcBeforeUnits();
    await reportTaskRunning(client, tsk);
    await renderMenu(a, await roles.get("Operator"));
    expect(await screen.findByText("Stop")).toBeTruthy();
    expect(screen.queryByText("Redeploy")).toBeNull();
  });
});
