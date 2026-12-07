// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { capture, fixtures } from "@/index";

export const viewport = { width: 1280, height: 1024 };

const ICD = "Oven";
const MESSAGE = "Telemetry";
// The Core creates this enumeration, with the entries Closed (0) and Open (1).
const ENUMERATION = "Valve";

/**
 * Stills for docs image `hardware/icds/words`: the options of the integer field `valve`
 * in the ICD editor. `picker` shows the open enumeration picker, and `words` shows the
 * linked enumeration with the word of the device for each entry.
 */
export default async (session: capture.CaptureSession): Promise<void> => {
  const { page } = session;
  const client = fixtures.connect();
  await client.icds.create({
    name: ICD,
    messages: [
      {
        name: MESSAGE,
        payload: {
          format: "json",
          fields: [
            { name: "time", pointer: "/ts", type: "timestamp", timeFormat: "unix_ms" },
            {
              name: "temperature",
              pointer: "/temperature",
              type: "float",
              units: "degC",
            },
            { name: "valve", pointer: "/valve", type: "integer" },
          ],
        },
      },
    ],
  });
  await client.close();
  await capture.logIn(session);
  await capture.searchPalette(session, ICD);
  const message = page.getByText(MESSAGE, { exact: true }).first();
  // The first open of the ICD editor waits on the dev server to build it.
  await session.waitFor(message, 3000);
  await session.click(message, { text: true, zoom: false });
  const options = page.getByRole("button", { name: "Options 3", exact: true });
  await session.waitFor(options);
  await session.click(options, { zoom: false });
  const picker = page.getByRole("button", { name: /^Enumeration/ }).first();
  await session.waitFor(picker);
  await session.click(picker, { zoom: false });
  const option = page.getByRole("option", { name: new RegExp(`^${ENUMERATION}\\b`) });
  await session.waitFor(option.first());
  await session.moveTo(option.first());
  await session.settle(600);
  await session.still("picker");

  await session.click(option.first(), { zoom: false });
  for (const [entry, word] of [
    ["Closed", "CLOSED"],
    ["Open", "OPEN"],
  ]) {
    const input = page.getByRole("textbox", { name: `${entry} word`, exact: true });
    await session.waitFor(input.first());
    await session.click(input.first(), { zoom: false });
    await session.type(word, 0);
  }
  // A click on the name of an entry ends the edit and keeps the dialog open.
  const name = page
    .getByRole("list", { name: "Entries" })
    .getByText("Closed", { exact: true });
  await session.click(name.first(), { text: true, zoom: false });
  await session.settle(1000);
  await session.still("words");
};
