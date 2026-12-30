// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Telem } from "@synnaxlabs/lyra/telem";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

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
    await screen.findByLabelText("Raw unit");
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

  describe("calibration dates", () => {
    const FUTURE = "Date is in the future";
    const EARLY = "Date is before the calibration";
    const today = Telem.Text.toUTCDay(TimeStamp.now());

    const renderDates = async (dates: { calibrated?: TimeStamp; due?: TimeStamp }) => {
      const wrapper = await createAsyncSynnaxWrapper({ client });
      const { key } = await client.scales.create({
        ...Scale.createDraft(`scale-${id.create()}`, "V", { lower: 0, upper: 10 }),
        ...dates,
      });
      render(<Scale.Editor scale={key} />, { wrapper });
      await screen.findByLabelText("Raw unit");
      return key;
    };

    const dateField = (label: string): HTMLElement =>
      screen.getByRole("button", { name: label });

    const hover = async (label: string): Promise<void> =>
      await act(async () => await userEvent.hover(dateField(label)));

    it("should warn on hover when the calibration is in the future", async () => {
      await renderDates({ calibrated: today.add(TimeSpan.days(2)) });
      expect(screen.queryByText(FUTURE)).toBeNull();
      expect(dateField("Calibrated").className).toContain("warning");
      expect(dateField("Due").className).not.toContain("warning");
      await hover("Calibrated");
      expect(await screen.findByText(FUTURE)).toBeTruthy();
    });

    it("should not warn about a calibration today that is due today", async () => {
      await renderDates({ calibrated: today, due: today });
      for (const label of ["Calibrated", "Due"])
        expect(dateField(label).className).not.toContain("warning");
    });

    it("should warn about a due date before the calibration and still save it", async () => {
      const key = await renderDates({
        calibrated: new TimeStamp("2026-03-03T00:00:00Z"),
        due: new TimeStamp("2099-03-03T00:00:00Z"),
      });
      fireEvent.click(screen.getByRole("button", { name: "Due" }));
      const field = screen.getByPlaceholderText("Dec 1, in 1 year");
      fireEvent.change(field, { target: { value: "2026-03-02" } });
      fireEvent.keyDown(field, { key: "Enter" });
      await hover("Due");
      expect(await screen.findByText(EARLY)).toBeTruthy();
      await waitFor(async () =>
        expect((await createTestClient().scales.retrieve(key)).due).toEqual(
          new TimeStamp("2026-03-02T00:00:00Z"),
        ),
      );
    });
  });
});
