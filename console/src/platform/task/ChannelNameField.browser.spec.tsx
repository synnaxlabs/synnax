// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";

import { Modals } from "@/platform/modals";
import { findLastButton } from "@/platform/modals/testutil";
import { Task } from "@/platform/task";
import {
  planChannelNames,
  renderInTaskForm,
  renderInTaskFormWithClient,
} from "@/platform/task/testutil";
import { Tree } from "@/platform/tree";

const path = deep.path<{ config: { channel: number } }>();

const stateIcon = (name: string): HTMLElement | null =>
  screen.queryByRole("img", { name });

const hoverTip = async (icon: HTMLElement): Promise<string> => {
  fireEvent.pointerOver(icon, { pointerType: "mouse" });
  return (await screen.findByRole("tooltip")).textContent;
};

describe("ChannelNameField", () => {
  it("should mark a channel that deploying will create as new", async () => {
    await renderInTaskForm(
      <Task.ChannelNameField channel={0} path={path.config.channel} />,
    );
    const icon = await screen.findByRole("img", { name: "New channel" });
    expect(await hoverTip(icon)).toBe("New channelDeploying the task creates it.");
  });

  it("should not mark a skipped channel as new", async () => {
    await renderInTaskForm(
      <Task.ChannelNameField channel={0} path={path.config.channel} skipped />,
    );
    await screen.findByPlaceholderText("Channel name");
    expect(stateIcon("New channel")).toBeNull();
  });

  describe("with a live client", () => {
    const client = createTestClient();

    const createChannel = async () =>
      await client.channels.create({
        name: uniqueName("live"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

    /** Creates a program that names the channel, so its rename opens the dialog. */
    const createProgram = async (name: string) =>
      await client.arcs.create({
        name: uniqueName("program"),
        type: "automation",
        source: {
          mode: "text",
          text: { raw: `func a() f64 {\n    return ${name}\n}` },
        },
      });

    /** Renders the field of ch, types name into it, and blurs it to commit. */
    const renameIn = async (ch: { key: number; name: string }, name: string) => {
      await renderInTaskFormWithClient(
        <Tree.Provider items={{}}>
          <Task.ChannelNameField channel={ch.key} path={path.config.channel} />
          <Modals.Stack />
        </Tree.Provider>,
        { client },
      );
      const input = await screen.findByDisplayValue(ch.name);
      fireEvent.focus(input);
      fireEvent.change(input, { target: { value: name } });
      fireEvent.blur(input);
      return input;
    };

    it("should show the planned name of a new channel, read only", async () => {
      const key = planChannelNames(client, [[path.config.channel, "tank_2"]]);
      await renderInTaskFormWithClient(
        <Task.ChannelNameField channel={0} path={path.config.channel} />,
        { client, values: { key } },
      );
      const input = await screen.findByDisplayValue<HTMLInputElement>("tank_2");
      expect(input.disabled).toBe(true);
    });

    it.each([
      ["the typed name", "tank"],
      ["a typed name with a space at each end", " tank "],
    ])("should say when a deploy numbers %s", async (_, typed) => {
      const key = planChannelNames(client, [[path.config.channel, "tank_2"]]);
      const Field = () => {
        const [name, setName] = useState(typed);
        return (
          <Task.ChannelNameField
            channel={0}
            path={path.config.channel}
            name={name}
            onNameChange={setName}
          />
        );
      };
      await renderInTaskFormWithClient(<Field />, { client, values: { key } });
      await screen.findByText("Saves as tank_2");
      // The plan is about the earlier name until the Core answers again.
      fireEvent.change(screen.getByDisplayValue("tank"), { target: { value: "oil" } });
      await waitFor(() => expect(screen.queryByText(/^Saves as/)).toBeNull());
    });

    it("should rename a channel that exists on the Core", async () => {
      const ch = await createChannel();
      const name = uniqueName("renamed");
      await renameIn(ch, name);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(name),
      );
      await screen.findByDisplayValue(name);
    });

    it("should save the name without the space at each end", async () => {
      const ch = await createChannel();
      const name = uniqueName("renamed");
      await renameIn(ch, ` ${name} `);
      await waitFor(async () =>
        expect((await client.channels.retrieve(ch.key)).name).toBe(name),
      );
    });

    it("should keep the old name when the user cancels the rename", async () => {
      const ch = await createChannel();
      const program = await createProgram(ch.name);
      const name = uniqueName("renamed");
      const input = await renameIn(ch, name);
      await screen.findByText(`Rename channel ${ch.name} to ${name}`);
      await screen.findByText(program.name);
      fireEvent.click(findLastButton("Cancel"));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(input).toHaveProperty("value", ch.name);
      expect((await client.channels.retrieve(ch.key)).name).toBe(ch.name);
    });

    it("should mark a missing channel and take a new name", async () => {
      const ch = await client.channels.create({
        name: uniqueName("gone"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await client.channels.delete(ch.key);
      const handleNameChange = vi.fn();
      await renderInTaskFormWithClient(
        <Task.ChannelNameField
          channel={ch.key}
          path={path.config.channel}
          onNameChange={handleNameChange}
        />,
        { client },
      );
      const icon = await screen.findByRole("img", { name: "Channel not found" });
      expect(await hoverTip(icon)).toBe(
        "Channel not foundIt may have been deleted. Deploying the task creates a new " +
          "channel with this name.",
      );
      const input = screen.getByPlaceholderText("Channel name");
      fireEvent.change(input, { target: { value: "renamed" } });
      expect(handleNameChange).toHaveBeenCalledWith("renamed");
    });

    it("should show the name of a channel that exists, with no state icon", async () => {
      const ch = await client.channels.create({
        name: uniqueName("live"),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await renderInTaskFormWithClient(
        <Task.ChannelNameField channel={ch.key} path={path.config.channel} />,
        { client },
      );
      await screen.findByDisplayValue(ch.name);
      expect(screen.queryByRole("img")).toBeNull();
    });
  });
});
