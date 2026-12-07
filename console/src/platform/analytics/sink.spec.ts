// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { Analytics } from "@/platform/analytics";

const createTransport = (): Analytics.Transport => ({
  capture: vi.fn(),
  exception: vi.fn(),
  identify: vi.fn(),
  reset: vi.fn(),
});

describe("Analytics.createSink", () => {
  it("should report a declared event with its properties", () => {
    const transport = createTransport();
    Analytics.createSink(transport).capture("task_started", { type: "opc_read" });
    expect(transport.capture).toHaveBeenCalledWith("task_started", {
      type: "opc_read",
    });
  });

  it("should log a vendor that throws instead of throwing to the caller", () => {
    // A capture runs inside the action it reports, such as a save, so a throw would
    // fail an action that succeeded.
    const failure = new Error("vendor failed");
    const transport = createTransport();
    const fail = () => {
      throw failure;
    };
    vi.mocked(transport.capture).mockImplementation(fail);
    vi.mocked(transport.exception).mockImplementation(fail);
    vi.mocked(transport.identify).mockImplementation(fail);
    vi.mocked(transport.reset).mockImplementation(fail);
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    const sink = Analytics.createSink(transport);
    sink.capture("plot_created", {});
    sink.exception({ error: new Error("failed to save") });
    sink.screen("schematic");
    sink.identify({ id: "user_a", email: "a@example.com" });
    sink.reset();
    expect(log.mock.calls).toEqual(
      Array(5).fill(["failed to send analytics", failure]),
    );
  });

  it("should drop an event whose number is not a real number", () => {
    // A duration read from a corrupt stored timestamp arrives as NaN. It satisfies the
    // signature, so only the schema stops it from reaching a vendor.
    const transport = createTransport();
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    Analytics.createSink(transport).capture("core_ready", {
      time_to_ready_ms: Number.NaN,
      starts: 1,
    });
    expect(transport.capture).not.toHaveBeenCalled();
    expect(log).toHaveBeenCalled();
  });

  it("should report an exception unchanged", () => {
    const transport = createTransport();
    const exception: Analytics.Exception = {
      error: new Error("panic: boom"),
      fingerprint: "core-crashed:main.work",
      goStack: [{ function: "main.work", file: "main.go", line: 32, inApp: false }],
    };
    Analytics.createSink(transport).exception(exception);
    expect(transport.exception).toHaveBeenCalledWith(exception);
  });

  it("should report a screen at a synthesized address", () => {
    const transport = createTransport();
    Analytics.createSink(transport).screen("schematic");
    expect(transport.capture).toHaveBeenCalledWith("$pageview", {
      $current_url: "https://desktop.synnaxlabs.com/schematic",
      $host: "desktop.synnaxlabs.com",
      $pathname: "/schematic",
    });
  });

  it("should identify the account", () => {
    const transport = createTransport();
    Analytics.createSink(transport).identify({ id: "user_a", email: "a@example.com" });
    expect(transport.identify).toHaveBeenCalledWith({
      id: "user_a",
      email: "a@example.com",
    });
  });

  it("should drop an account without an ID", () => {
    // A machine linked before the link carried the ID has none. Identifying it as the
    // empty string would merge every such machine into one person.
    const transport = createTransport();
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    Analytics.createSink(transport).identify({ id: "", email: "a@example.com" });
    expect(transport.identify).not.toHaveBeenCalled();
    expect(log).toHaveBeenCalled();
  });

  it("should drop a screen whose tab is not an identifier", () => {
    // Panel names are user-written, so one reaching screen would send a name the user
    // typed. Every real tab type is an identifier.
    const transport = createTransport();
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    Analytics.createSink(transport).screen("Fuel system P&ID");
    expect(transport.capture).not.toHaveBeenCalled();
    expect(log).toHaveBeenCalled();
  });
});
