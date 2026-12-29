// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import {
  createBrowsedController,
  createController,
  createItem,
  createStructure,
  type ListedTags,
} from "@/feature/logix/testutil";
import { CaptureStatuses, createConsoleWrapper, HaulProvider } from "@/testutil";

const client = createTestClient();

const renderBrowser = async (held: ListedTags) => {
  const { controller, commands } = await createBrowsedController(client, held);
  const { wrapper } = await createConsoleWrapper({ client });
  const statuses: Status.NotificationSpec[] = [];
  render(
    <HaulProvider>
      <Logix.Controller.Browser controller={controller} />
      <CaptureStatuses
        onStatuses={(next) => statuses.splice(0, statuses.length, ...next)}
      />
    </HaulProvider>,
    { wrapper },
  );
  return { controller, commands, statuses };
};

const findItem = async (name: RegExp): Promise<HTMLElement> =>
  await screen.findByRole("treeitem", { name });

const PRESSURE = createItem("Pressure");
const TANK = createStructure("Tank", 300);
const RATE = createItem("Program:Main.Rate", { type: "DINT", dataType: "int32" });

describe("Browser", () => {
  it("should list the tags of a program under it from the first reply", async () => {
    const { controller, commands } = await renderBrowser({ tags: [PRESSURE, RATE] });
    await screen.findByText("Pressure");
    expect(screen.queryByText("Rate")).toBeNull();
    fireEvent.click(screen.getByText("Main"));
    await screen.findByText("Rate");
    expect(commands).toEqual([{ address: controller.address, path: controller.path }]);
  });

  it("should find a tag of a program that is closed", async () => {
    await renderBrowser({ tags: [PRESSURE, RATE] });
    await screen.findByText("Pressure");
    fireEvent.change(screen.getByPlaceholderText("Filter tags"), {
      target: { value: "rate" },
    });
    await screen.findByText("Rate");
    expect(screen.queryByText("Pressure")).toBeNull();
  });

  it("should name the members of a structure after it", async () => {
    const { commands } = await renderBrowser({
      tags: [TANK],
      structures: { 300: [createItem("Level"), createStructure("Pump", 301)] },
    });
    fireEvent.click(await screen.findByText("Tank"));
    await screen.findByText("Tank.Level");
    await screen.findByText("Tank.Pump");
    expect(commands).toHaveLength(2);
    expect(commands[1]).toMatchObject({ structure: 300 });
  });

  it("should list the elements of an array with the last index first", async () => {
    const { commands } = await renderBrowser({
      tags: [createItem("Grid", { dims: [2, 3] })],
    });
    fireEvent.click(await screen.findByText("Grid"));
    await screen.findByText("Grid[0,0]");
    const elements = screen
      .getAllByRole("treeitem")
      .map((item) => item.textContent)
      .filter((text) => text?.includes("Grid[") === true);
    expect(elements).toEqual([
      "Grid[0,0]REAL",
      "Grid[0,1]REAL",
      "Grid[0,2]REAL",
      "Grid[1,0]REAL",
      "Grid[1,1]REAL",
      "Grid[1,2]REAL",
    ]);
    expect(commands).toHaveLength(1);
  });

  it("should open only what holds other tags", async () => {
    await renderBrowser({ tags: [PRESSURE, TANK] });
    expect((await findItem(/Pressure/)).getAttribute("aria-expanded")).toBeNull();
    expect((await findItem(/Tank/)).getAttribute("aria-expanded")).toBe("false");
  });

  it("should not drag a tag of a type that Synnax does not read", async () => {
    await renderBrowser({
      tags: [PRESSURE, createItem("Span", { type: "LTIME", dataType: "" })],
    });
    expect((await findItem(/Pressure/)).getAttribute("draggable")).toBe("true");
    expect((await findItem(/Span/)).getAttribute("draggable")).not.toBe("true");
  });

  it("should leave a tag that Synnax does not read out of a drag of several", async () => {
    await renderBrowser({
      tags: [
        PRESSURE,
        createItem("Speed"),
        createItem("Span", { type: "LTIME", dataType: "" }),
      ],
    });
    fireEvent.click(await screen.findByText("Pressure"));
    fireEvent.click(screen.getByText("Speed"), { ctrlKey: true });
    fireEvent.click(screen.getByText("Span"), { ctrlKey: true });
    fireEvent.dragStart(await findItem(/Pressure/), {
      dataTransfer: new DataTransfer(),
    });
    expect(document.querySelector(".lyra-haul-preview__count")?.textContent).toBe("2");
  });

  it("should count the tags of programs when a limit cuts the list", async () => {
    const { controller, statuses } = await renderBrowser({
      tags: [PRESSURE, RATE, createItem("Program:Main.Speed")],
      truncated: true,
    });
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          variant: "warning",
          name: controller.name,
          message: "Showing the first 3 tags",
        }),
      ),
    );
  });

  it("should fade a long name and keep its type inside the panel", async () => {
    await renderBrowser({
      tags: [createItem("ReactorFeedPumpDischargePressureTransmitterScaled")],
    });
    const name = await screen.findByText(/^ReactorFeedPump/);
    const tree = screen.getByRole("tree");
    tree.style.width = "200px";
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    expect(tree.scrollWidth).toBe(tree.clientWidth);
    const type = screen.getByText("REAL");
    expect(type.scrollWidth).toBe(type.clientWidth);
    expect(type.getBoundingClientRect().right).toBeLessThan(
      tree.getBoundingClientRect().right,
    );
  });

  it("should say why the tags are missing, clear of the edges of the panel", async () => {
    const controller = await createController(client);
    const { wrapper } = await createConsoleWrapper({ client });
    render(
      <main style={{ display: "flex", width: 200, height: 300 }}>
        <Logix.Controller.Browser controller={controller} />
      </main>,
      { wrapper },
    );
    const message = await screen.findByText("Failed to browse tags");
    const reason = message.nextElementSibling!.getBoundingClientRect();
    const panel = screen.getByRole("main").getBoundingClientRect();
    expect(reason.width).toBeGreaterThan(0);
    expect(reason.left).toBeGreaterThan(panel.left + 5);
    expect(reason.right).toBeLessThan(panel.right - 5);
  });
});
