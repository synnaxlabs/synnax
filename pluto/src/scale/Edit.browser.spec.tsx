// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, TimeStamp } from "@synnaxlabs/x";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Scale } from "@/scale";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Scale.Editor", () => {
  it("should set and clear the date that the calibration is due", async () => {
    const wrapper = await createAsyncSynnaxWrapper({ client });
    const { key } = await client.scales.create({
      ...Scale.createDraft(`scale-${id.create()}`, "V", { lower: 0, upper: 10 }),
      due: new TimeStamp("2027-03-03T00:00:00Z"),
    });
    const due = async (): Promise<TimeStamp | undefined> =>
      (await createTestClient().scales.retrieve(key)).due;
    render(<Scale.Editor scale={key} />, { wrapper });

    // The fields stay read-only until the Core answers what the user can edit.
    await screen.findByLabelText("Unit of the reading");
    fireEvent.click(screen.getByRole("button", { name: "Due" }));
    const field = screen.getByPlaceholderText<HTMLInputElement>("Dec 1, in 1 year");
    expect(field.value).toBe("2027-03-03");
    fireEvent.change(field, { target: { value: "2028-12-01 15:30" } });
    fireEvent.keyDown(field, { key: "Enter" });
    await waitFor(async () =>
      expect(await due()).toEqual(new TimeStamp("2028-12-01T00:00:00Z")),
    );

    fireEvent.click(screen.getByRole("button", { name: "Due" }));
    fireEvent.click(await screen.findByText("No date"));
    await waitFor(async () => expect(await due()).toBeUndefined());
  });
});
