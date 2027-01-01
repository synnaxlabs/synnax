// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { log, Synnax, text } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Toolbar } from "@/feature/log/toolbar";
import { client, renderLog } from "@/feature/log/toolbar/testutil";

const roles = new RoleClients(client);

const renderProperties = async (overrides: Partial<log.New> = {}, as?: Synnax) => {
  const { key } = await renderLog(Toolbar, { log: overrides, as });
  fireEvent.click(await screen.findByText("Properties"));
  return key;
};

const openPicker = async (style: string) =>
  fireEvent.click(await screen.findByRole("button", { name: `Text style ${style}` }));

describe("Log toolbar text style", () => {
  it("persists the text style that the log takes", async () => {
    const key = await renderProperties();
    const readout = await client.textStyles.retrieve({ name: "Readout" });
    await openPicker("Label");
    fireEvent.click(await screen.findByRole("option", { name: "Readout" }));
    await waitFor(async () =>
      expect((await client.logs.retrieve(key)).textStyle).toEqual({
        type: "named",
        key: readout.key,
      }),
    );
  });

  it("keeps the color of the style when the log takes a size of its own", async () => {
    const color: NonNullable<text.Style["color"]> = {
      type: "fixed",
      value: [255, 0, 0, 255],
    };
    const style = await client.textStyles.create({
      name: uniqueName("style"),
      size: 18,
      weight: 700,
      color,
    });
    const key = await renderProperties({
      textStyle: { type: "named", key: style.key },
    });
    await openPicker(style.name);
    fireEvent.click(await screen.findByText("Custom"));
    const size = await screen.findByRole("textbox", { name: "Size" });
    fireEvent.change(size, { target: { value: "22" } });
    fireEvent.blur(size);
    await waitFor(async () =>
      expect(await client.logs.retrieve(key)).toMatchObject({
        textStyle: { type: "fixed", size: 22, weight: 700 },
        textColor: color,
      }),
    );
  });

  it("should open no style picker for a viewer", async () => {
    await renderProperties({}, await roles.get("Viewer"));
    const trigger = await screen.findByRole("button", { name: "Text style Label" });
    expect(trigger.getAttribute("aria-disabled")).toBe("true");
  });
});
