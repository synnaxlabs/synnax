// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, id } from "@synnaxlabs/x";
import { act, fireEvent, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { createEntry, createEnumeration } from "@/enumeration/testutil";
import { renderNode } from "@/schematic/node/fieldtest";
import { Button } from "@/schematic/node/general/button";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const client = createTestClient();

const PRIMARY = color.hex(theme.themeZ.parse(theme.SYNNAX_LIGHT).colors.primary.z);

type Field = "deleted" | "stale" | "unmatched";

const Reports = ({ field }: { field: Field }): ReactElement => (
  <output data-testid={field}>
    {[...Problem.useReports()]
      .filter(([, report]) => report[field].length > 0)
      .map(([key, { name }]) => `${key}: ${name}`)
      .join()}
  </output>
);

const createChannel = async (): Promise<channel.Key> => {
  const { key } = await client.channels.create({
    name: `abort_${id.create()}`,
    dataType: DataType.UINT8,
    virtual: true,
  });
  return key;
};

interface RenderButtonOptions {
  /** The values that the channels hold, by key. */
  values?: Record<number, number>;
  /** Whether each channel stops before it sends. */
  stale?: boolean;
}

const renderButton = async (
  config: Partial<schematic.ButtonNodeConfig>,
  { values, stale = false }: RenderButtonOptions = {},
) => {
  const { factory, sources, sinks } = TelemTest.createChannels(values);
  const indicators = stale
    ? stalenessTest.createRegistry(
        stateIndicator.StateIndicator.TYPE,
        stateIndicator.stateZ,
      )
    : stateIndicator.REGISTRY;
  const Synnax = await createAsyncSynnaxWrapper({
    client,
    additionalRegistry: { ...button.REGISTRY, ...indicators },
    telemFactories: [factory],
    renderContext: canvasTest.record(),
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Synnax>
      <Problem.Provider visible editable={false}>
        {children}
        <Reports field="deleted" />
        <Reports field="stale" />
        <Reports field="unmatched" />
      </Problem.Provider>
    </Synnax>
  );
  const result = renderNode(
    Wrapper,
    <Button.spec.Node
      nodeKey="n1"
      name="N1"
      selected={false}
      onNameChange={() => {}}
      onConfigChange={() => {}}
      config={schematic.buttonNodeConfigZ.parse({
        variant: "button",
        label: { text: "Abort" },
        ...config,
      })}
    />,
  );
  return {
    ...result,
    sinks,
    send: (key: channel.Key, value: number) =>
      act(async () => sources.get(key)?.setValue(value)),
    strip: () =>
      result.container.querySelector<HTMLElement>(".pluto-symbol-strip__state"),
    stateColor: () =>
      result.container
        .querySelector<HTMLElement>(".pluto-symbol-strip__state")
        ?.style.getPropertyValue("--pluto-symbol-state"),
    face: () => result.getByText("Abort").closest("button"),
  };
};

describe("Button.Symbol", () => {
  it("should show a badge for its deleted channel, and report it by its text", async () => {
    const commandChannel = await createChannel();
    await client.channels.delete(commandChannel);
    const { getByTestId, queryByRole, face } = await renderButton({ commandChannel });
    await waitFor(() => expect(getByTestId("deleted").textContent).toBe("n1: Abort"), {
      timeout: 5000,
    });
    expect(queryByRole("img", { name: "Deleted channel" })).not.toBeNull();
    expect(queryByRole("img", { name: "No channel set" })).toBeNull();
    expect(face()?.getAttribute("aria-disabled")).toBe("true");
  });

  it("should still send when the Core deletes only its state channel", async () => {
    const commandChannel = await createChannel();
    const stateChannel = await createChannel();
    await client.channels.delete(stateChannel);
    const { getByTestId, queryByRole, face, sinks } = await renderButton({
      commandChannel,
      stateChannel,
    });
    await waitFor(() => expect(getByTestId("deleted").textContent).toBe("n1: Abort"), {
      timeout: 5000,
    });
    expect(queryByRole("img", { name: "Deleted channel" })).not.toBeNull();
    const button = face();
    expect(button?.getAttribute("aria-disabled")).toBeNull();
    if (button != null) fireEvent.click(button);
    await waitFor(() => expect(sinks.get(commandChannel)?.values).toEqual([1]));
  });

  describe("state", () => {
    it("should have no strip without a state channel", async () => {
      const { strip } = await renderButton({ commandChannel: 1 });
      expect(strip()).toBeNull();
    });

    it("should fill its strip with the primary color for each value but zero", async () => {
      const { strip, send, stateColor } = await renderButton({ stateChannel: 2 });
      expect(strip()).not.toBeNull();
      expect(stateColor()).toBe("");
      await send(2, 1);
      await waitFor(() => expect(stateColor()).toBe(PRIMARY));
      await send(2, 0);
      await waitFor(() => expect(stateColor()).toBe(""));
      await send(2, 7);
      await waitFor(() => expect(stateColor()).toBe(PRIMARY));
    });

    it("should report what the device says, and not what the button sends", async () => {
      const { send, face, stateColor, sinks } = await renderButton(
        { commandChannel: 1, stateChannel: 2 },
        { values: { 2: 0 } },
      );
      const button = face();
      if (button != null) fireEvent.click(button);
      await waitFor(() => expect(sinks.get(1)?.values).toEqual([1]));
      expect(stateColor()).toBe("");
      await send(2, 1);
      await waitFor(() => expect(stateColor()).toBe(PRIMARY));
    });

    it("should take the color of an entry, and the primary color for an on without one", async () => {
      const { key: enumeration } = await createEnumeration(client, [
        createEntry("Closed", 0),
        createEntry("Opening", 1, {
          color: { type: "fixed", value: color.construct("#ffaa00") },
        }),
        createEntry("Open", 2),
      ]);
      const stateChannel = await createChannel();
      const { send, stateColor, getByTestId } = await renderButton({
        stateChannel,
        enumeration,
      });
      await send(stateChannel, 1);
      await waitFor(() => expect(stateColor()).toBe("#ffaa00"));
      await send(stateChannel, 2);
      await waitFor(() => expect(stateColor()).toBe(PRIMARY));
      await send(stateChannel, 0);
      await waitFor(() => expect(stateColor()).toBe(""));
      expect(getByTestId("unmatched").textContent).toBe("");
      await send(stateChannel, 9);
      await waitFor(() =>
        expect(getByTestId("unmatched").textContent).toBe("n1: Abort"),
      );
      expect(stateColor()).toBe("");
    });

    it("should report a stale state, and still send", async () => {
      const [commandChannel, stateChannel] = [
        await createChannel(),
        await createChannel(),
      ];
      const { findByRole, getByTestId, face } = await renderButton(
        { commandChannel, stateChannel },
        { stale: true },
      );
      await findByRole("img", { name: "Stale" });
      await waitFor(() => expect(getByTestId("stale").textContent).toBe("n1: Abort"));
      expect(face()?.getAttribute("aria-disabled")).toBeNull();
    });
  });
});
