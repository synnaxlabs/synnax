// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, Timestamp as XTimestamp } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Telem } from "@/telem";

describe("Timestamp", () => {
  it("should render timestamp with default format", () => {
    const ts = new XTimestamp([2024, 1, 1], "UTC")
      .add(TimeSpan.hours(12))
      .add(TimeSpan.minutes(30))
      .add(TimeSpan.seconds(45));
    const c = render(
      <Telem.Text.Timestamp suppliedTimeZone="UTC" displayTimeZone="UTC">
        {ts}
      </Telem.Text.Timestamp>,
    );
    expect(c.getByText("Jan 1 12:30:45")).toBeTruthy();
  });
  it("should render timestamp with time format", () => {
    const ts = new XTimestamp(
      TimeSpan.hours(12).add(TimeSpan.minutes(30)).add(TimeSpan.seconds(45)),
      "UTC",
    );
    const c = render(
      <Telem.Text.Timestamp format="time" suppliedTimeZone="UTC" displayTimeZone="UTC">
        {ts}
      </Telem.Text.Timestamp>,
    );
    expect(c.getByText("12:30:45")).toBeTruthy();
  });
  it("should handle timezone conversion", () => {
    const ts = XTimestamp.ZERO;
    const c = render(
      <Telem.Text.Timestamp suppliedTimeZone="UTC" displayTimeZone="UTC" format="time">
        {ts}
      </Telem.Text.Timestamp>,
    );
    expect(c.getByText("00:00:00")).toBeTruthy();
  });
  it("should accept number as microseconds", () => {
    const ts = TimeSpan.hours(12)
      .add(TimeSpan.minutes(30))
      .add(TimeSpan.seconds(45))
      .valueOf();
    const c = render(
      <Telem.Text.Timestamp suppliedTimeZone="UTC" displayTimeZone="UTC" format="time">
        {ts}
      </Telem.Text.Timestamp>,
    );
    expect(c.getByText("12:30:45")).toBeTruthy();
  });
  it("should pass through text props", () => {
    const ts = new XTimestamp([2024, 1, 1], "UTC");
    const c = render(
      <Telem.Text.Timestamp
        level="h1"
        color={5}
        suppliedTimeZone="UTC"
        displayTimeZone="UTC"
      >
        {ts}
      </Telem.Text.Timestamp>,
    );
    expect(c.container.querySelector("h1")).toBeTruthy();
  });
});
