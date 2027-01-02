// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Input } from "@/input";

const at = (iso: string): string => String(new TimeStamp(new Date(iso)).valueOf());

// A browser spec cannot set the time zone, so these run in jsdom.
describe("Input.DateTime near a clock change", () => {
  beforeEach(() => {
    vi.stubEnv("TZ", "America/New_York");
    vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
    vi.setSystemTime(new Date("2026-11-03T20:00:00Z"));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllEnvs();
  });

  const edit = (text: string, bound?: Input.Bound) => {
    const onChange = vi.fn();
    render(
      <Input.DateTime
        value={at("2026-11-01T00:00:00Z")}
        onChange={onChange}
        bound={bound}
        aria-label="Time"
      />,
    );
    fireEvent.click(screen.getByLabelText("Time"));
    // jsdom keeps a shown popover hidden.
    const field = screen.getByRole("textbox", { hidden: true });
    fireEvent.change(field, { target: { value: text } });
    return { field, onChange };
  };

  const commit = (text: string): unknown => {
    const { field, onChange } = edit(text);
    fireEvent.keyDown(field, { key: "Enter" });
    return onChange.mock.calls[0]?.[0];
  };

  it("should commit a typed time of day in local time", () => {
    expect(commit("yesterday at 1pm")).toBe(at("2026-11-02T18:00:00Z"));
  });

  it("should commit a typed day at its local midnight", () => {
    expect(commit("yesterday")).toBe(at("2026-11-02T05:00:00Z"));
  });

  it("should commit a typed count of hours as elapsed time", () => {
    expect(commit("2 hours ago")).toBe(at("2026-11-03T18:00:00Z"));
  });

  it("should commit a time in a zone the text names", () => {
    expect(commit("yesterday 1pm pacific time")).toBe(at("2026-11-02T21:00:00Z"));
  });

  it("should offer the last millisecond of a typed day as an end", () => {
    const { onChange } = edit("yesterday", "end");
    fireEvent.click(screen.getByText(/^end of yesterday/));
    expect(onChange).toHaveBeenCalledWith(at("2026-11-03T04:59:59.999Z"));
  });

  it("should offer both ends of the clock hour for an end", () => {
    const { onChange } = edit("this hour", "end");
    expect(screen.getByText(/^start of this hour/)).toBeDefined();
    fireEvent.click(screen.getByText(/^end of this hour/));
    expect(onChange).toHaveBeenCalledWith(at("2026-11-03T20:59:59.999Z"));
  });

  it.each([
    ["monday", "2026-11-09T05:00:00Z"],
    ["oct 31", "2027-10-31T04:00:00Z"],
  ])("should read %s as the next one", (text, expected) => {
    expect(commit(text)).toBe(at(expected));
  });

  it.each([
    [
      "monday 1pm to yesterday 4pm",
      "2026-11-03T20:00:00Z",
      "2026-11-02T18:00:00Z",
      "2026-11-02T21:00:00Z",
    ],
    [
      "start of monday to end of friday",
      "2026-11-04T20:00:00Z",
      "2026-11-09T05:00:00Z",
      "2026-11-14T05:00:00Z",
    ],
    [
      "monday dec 21 to end of friday dec 25",
      "2026-11-03T20:00:00Z",
      "2026-12-21T05:00:00Z",
      "2026-12-26T05:00:00Z",
    ],
  ])("should offer both ends of %s", (text, now, start, end) => {
    vi.setSystemTime(new Date(now));
    expect(commit(text)).toBe(at(start));
    cleanup();
    const { field, onChange } = edit(text, "end");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(at(end));
  });

  it("should count the last hour back from now", () => {
    expect(commit("last hour")).toBe(at("2026-11-03T19:00:00Z"));
  });

  it.each([
    ["next hour", "2026-11-03T21:00:00Z"],
    ["next 2 hours", "2026-11-03T22:00:00Z"],
    ["last hour", "2026-11-03T20:00:00Z"],
    ["yesterday 1pm to 3pm", "2026-11-02T20:00:00Z"],
  ])("should commit the end of %s for an end", (text, end) => {
    const { field, onChange } = edit(text, "end");
    expect(screen.getAllByText(new RegExp(text))).toHaveLength(2);
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(at(end));
  });

  it("should commit the last millisecond of a day for its end", () => {
    expect(commit("end of yesterday")).toBe(at("2026-11-03T04:59:59.999Z"));
  });

  it("should keep a time in the second pass of a repeated hour", () => {
    const onChange = vi.fn();
    const value = at("2026-11-01T06:30:00Z");
    render(<Input.DateTime value={value} onChange={onChange} aria-label="Time" />);
    fireEvent.click(screen.getByLabelText("Time"));
    const field = screen.getByRole<HTMLInputElement>("textbox", { hidden: true });
    expect(field.value).toBe("2026-11-01 01:30:00");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should offer one reading for a phrase that names an instant", () => {
    edit("in 2 hours", "end");
    expect(screen.getAllByText(/in 2 hours/)).toHaveLength(1);
  });
});
