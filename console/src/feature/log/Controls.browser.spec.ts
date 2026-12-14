// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { aether } from "@synnaxlabs/pluto/ether";
import { TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, screen } from "@testing-library/react";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Log } from "@/feature/log";
import { renderLog } from "@/feature/log/toolbar/testutil";

const stateZ = z.looseObject({ empty: z.boolean().default(true) });
const methodsZ = {
  seek: z.function({ input: z.tuple([z.string()]), output: z.void() }),
};

const seeks = vi.fn();

// The real worker needs a canvas. The stub holds entries so the controls show.
class WorkerStub
  extends aether.Leaf<typeof stateZ, {}, typeof methodsZ>
  implements aether.HandlersFromSchema<typeof methodsZ>
{
  static readonly TYPE = "log";
  override schema = stateZ;
  override methods = methodsZ;

  override afterUpdate(): void {
    if (this.state.empty) this.setState((s) => ({ ...s, empty: false }));
  }

  seek(time: string): void {
    seeks(time);
  }
}

const REGISTRY = { [WorkerStub.TYPE]: WorkerStub };

const { Content } = Log.TABS[log.TYPE_RESOURCE_ID.type];

beforeAll(Content.preload);

const enterTime = async (text: string): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: "Go to a time" }));
  const input = await screen.findByRole("textbox");
  fireEvent.change(input, { target: { value: text } });
  fireEvent.keyDown(input, { key: "Enter" });
  await act(async () => {});
};

describe("log/Controls", () => {
  beforeEach(() => seeks.mockClear());

  it("should seek to a time read in the log's time zone", async () => {
    await renderLog(Content, {
      additionalRegistry: REGISTRY,
      log: { timeZone: "UTC" },
    });
    await enterTime("2026-08-23 14:05:00");
    const time = TimeStamp.parse("2026-08-23 14:05:00", "UTC");
    expect(seeks).toHaveBeenCalledWith(time?.valueOf().toString());
  });

  it("should not seek to text that is not a time", async () => {
    await renderLog(Content, { additionalRegistry: REGISTRY });
    await enterTime("yesterday-ish");
    expect(seeks).not.toHaveBeenCalled();
    expect(screen.getByText("Not a time")).toBeDefined();
  });

  it("should lay the controls out in one row", async () => {
    await renderLog(Content, { additionalRegistry: REGISTRY });
    const toolbar = await screen.findByRole("toolbar");
    expect(getComputedStyle(toolbar).flexDirection).toBe("row");
  });

  it("should draw the time button the size of the pause button", async () => {
    await renderLog(Content, { additionalRegistry: REGISTRY });
    const time = getComputedStyle(
      await screen.findByRole("button", { name: "Go to a time" }),
    );
    const pause = getComputedStyle(screen.getByLabelText("Pause scrolling"));
    expect(time.width).toBe(pause.width);
    expect(time.height).toBe(pause.height);
  });

  it("should keep the log menu closed on a right click in the time field", async () => {
    await renderLog(Content, { additionalRegistry: REGISTRY });
    fireEvent.click(await screen.findByRole("button", { name: "Go to a time" }));
    expect(fireEvent.contextMenu(await screen.findByRole("textbox"))).toBe(false);
    await act(async () => {});
    expect(screen.queryByRole("menuitem", { name: /Copy/ })).toBeNull();
    fireEvent.contextMenu(screen.getByRole("log"));
    expect(await screen.findByRole("menuitem", { name: /Copy/ })).toBeDefined();
  });
});
