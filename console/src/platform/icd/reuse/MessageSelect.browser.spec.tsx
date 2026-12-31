// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { fireEvent, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ICD } from "@/platform/icd";
import { renderWithConsole } from "@/testutil";

const createOption = (name: string): ICD.Reuse.Option => ({
  icd: uuid.create(),
  name: "Oven",
  fit: {
    message: icd.messageZ.parse({ name, payload: { format: "json", fields: [] } }),
    missing: [],
  },
});

const READING = createOption("reading");

const openSelect = async (
  props: Pick<ICD.Reuse.MessageSelectProps, "value" | "onChange">,
): Promise<void> => {
  await renderWithConsole(
    <ICD.Reuse.MessageSelect
      title="plant/oven"
      options={[READING, createOption("command")]}
      {...props}
    />,
  );
  fireEvent.click(screen.getByLabelText("Message of plant/oven"));
  await screen.findByText("command of Oven");
};

describe("ICD.Reuse.MessageSelect", () => {
  it("should pin Create message below the list of messages", async () => {
    await openSelect({ value: READING.fit.message.key, onChange: vi.fn() });
    const names = screen.getAllByRole("option").map((o) => o.textContent);
    expect(names).toEqual(["reading of Oven", "command of Oven", "Create message"]);
    const listed = within(screen.getByRole("listbox")).getAllByRole("option");
    expect(listed).toHaveLength(2);
  });

  it("should choose a new message when the user picks Create message", async () => {
    const onChange = vi.fn();
    await openSelect({ value: READING.fit.message.key, onChange });
    fireEvent.click(screen.getByRole("option", { name: "Create message" }));
    expect(onChange).toHaveBeenCalledExactlyOnceWith(null);
  });

  it("should choose a message when the user picks it over Create message", async () => {
    const onChange = vi.fn();
    await openSelect({ onChange });
    fireEvent.click(screen.getByRole("option", { name: "reading of Oven" }));
    expect(onChange).toHaveBeenCalledExactlyOnceWith(READING.fit.message.key);
  });
});
