// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, type Synnax as Client, task } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Arc } from "@/platform/arc";
import { createArc, createBoundArc } from "@/platform/arc/testutil";
import {
  awaitCommand,
  reportTaskRunning,
  reportTaskStopped,
} from "@/platform/task/testutil";
import { renderResourceMenu } from "@/platform/tree/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createConsoleWrapper, createTestStore, renderSuspended } from "@/testutil";

const client = createTestClient();
const CORE = createCore("test");
const roles = new RoleClients(client);

// Only the keys reach the menu, as from a surface that holds no Arc.
const renderMenu = async (a: arc.Arc, as: Client = client): Promise<void> => {
  await renderResourceMenu(<Arc.ContextMenu keys={[a.key]} onRename={() => {}} />, {
    client: as,
  });
};

describe("Arc.ContextMenu", () => {
  it("should leave out Edit when the surface replaces it", async () => {
    const a = await createArc();
    await renderResourceMenu(
      <Arc.ContextMenu keys={[a.key]} onRename={() => {}} replacedItems={["edit"]} />,
      { client },
    );
    // Rename needs the same grant as Edit.
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(screen.queryByText("Edit")).toBeNull();
  });

  it("should offer the write actions to an engineer", async () => {
    await renderMenu(await createArc(), await roles.get("Engineer"));
    expect(await screen.findByText("Edit")).toBeTruthy();
    expect(await screen.findByText("Rename")).toBeTruthy();
    expect(await screen.findByText("Delete")).toBeTruthy();
  });

  it("should copy the Arc as JSON", async () => {
    const writeText = stubClipboardWriteText();
    const a = await createArc();
    await renderMenu(a);
    fireEvent.click(await screen.findByText("Copy as JSON"));
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(JSON.parse(writeText.mock.calls[0][0])).toMatchObject({
      key: a.key,
      name: a.name,
    });
  });

  it("should copy a link to the Arc", async () => {
    const writeText = stubClipboardWriteText();
    const a = await createArc();
    const store = await createTestStore({
      preloadedState: createCoreState([CORE], CORE.key),
    });
    const { wrapper } = await createConsoleWrapper({ client, store });
    await renderSuspended(<Arc.ContextMenu keys={[a.key]} />, { wrapper });
    fireEvent.click(await screen.findByText("Copy link"));
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        expect.stringContaining(`?type=arc&key=${a.key}`),
      ),
    );
  });

  it("should leave out Copy as JSON for several Arcs", async () => {
    const keys = [(await createArc()).key, (await createArc()).key];
    await renderResourceMenu(<Arc.ContextMenu keys={keys} />, { client });
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Copy as JSON")).toBeNull();
  });

  it("should offer Reload Console", async () => {
    await renderMenu(await createArc());
    expect(await screen.findByText("Reload Console")).toBeTruthy();
  });

  it("should follow whether the running task of the arc drifted", async () => {
    const { arc: a, task: tsk } = await createBoundArc();
    await reportTaskRunning(client, tsk, "stale");
    await renderMenu(a);
    expect(await screen.findByText("Redeploy")).toBeTruthy();
    await act(async () => await reportTaskRunning(client, tsk));
    await waitFor(() => expect(screen.queryByText("Redeploy")).toBeNull());
  });

  it("should start the stopped task of the arc", async () => {
    const { arc: a, task: tsk } = await createBoundArc();
    await reportTaskStopped(client, tsk);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await renderMenu(a);
      const start = await screen.findByText("Start");
      expect(screen.queryByText("Stop")).toBeNull();
      fireEvent.click(start);
      expect((await awaitCommand(streamer, tsk.key)).type).toBe("start");
    } finally {
      streamer.close();
    }
  });

  it("should stop the running task of the arc", async () => {
    const { arc: a, task: tsk } = await createBoundArc();
    await reportTaskRunning(client, tsk);
    const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
    try {
      await renderMenu(a);
      const stop = await screen.findByText("Stop");
      expect(screen.queryByText("Start")).toBeNull();
      fireEvent.click(stop);
      expect((await awaitCommand(streamer, tsk.key)).type).toBe("stop");
    } finally {
      streamer.close();
    }
    await reportTaskStopped(client, tsk);
  });

  it.each(["Viewer", "Operator"] as const)(
    "should withhold the write actions from a %s",
    async (role) => {
      await renderMenu(await createArc(), await roles.get(role));
      expect(await screen.findByText("Copy link")).toBeTruthy();
      expect(screen.queryByText("Edit")).toBeNull();
      expect(screen.queryByText("Rename")).toBeNull();
      expect(screen.queryByText("Delete")).toBeNull();
    },
  );
});
