// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type arc,
  type calculation,
  channel,
  connection,
  type rack,
  type resource,
  status,
  task,
} from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import type { Node } from "@/schematic/node";
import { Problem } from "@/schematic/problem";

const TASK = "0b8b2b5e-6d5c-4b9a-9f0e-6c1c0a3f7a01";
const OTHER_TASK = "0b8b2b5e-6d5c-4b9a-9f0e-6c1c0a3f7a02";
const ARC: arc.Key = "0b8b2b5e-6d5c-4b9a-9f0e-6c1c0a3f7a03";
const CALCULATION = "0b8b2b5e-6d5c-4b9a-9f0e-6c1c0a3f7a04";
const HASH = "deployed";

const report = (props: Partial<Node.Indicator.Report> = {}): Node.Indicator.Report => ({
  name: "PT-101",
  stale: [],
  missing: [],
  unmatched: [],
  unreadable: [],
  deleted: false,
  ...props,
});

const taskStatus = (
  running: boolean,
  props: Partial<status.Crude> = {},
): Problem.Records["tasks"][number]["status"] =>
  status.create<ReturnType<typeof task.statusDetailsZ>>({
    variant: running ? "success" : "info",
    message: running ? "Task started" : "Task stopped",
    ...props,
    details: { running, cmd: "", configHash: HASH, rack: 1 },
  });

const newTask = (
  props: Partial<Problem.Records["tasks"][number]> = {},
): Problem.Records["tasks"][number] => ({
  key: TASK,
  name: "Fuel sensors",
  rack: 1,
  configHash: HASH,
  status: taskStatus(true),
  ...props,
});

const newRack = (running: boolean): Problem.Records["racks"][number] => ({
  key: 1,
  name: "Test stand Driver",
  status: status.create<typeof rack.statusDetailsZ>({
    variant: running ? "success" : "warning",
    message: running ? "Driver running" : "Driver not running",
    description: running ? "" : "Check that the Driver is running.",
    details: { running },
  }),
});

const writtenBy = (
  id: resource.ID,
  points: Partial<channel.Point>[] = [],
): channel.Use => ({
  id,
  direction: "write",
  points: points.map((point) => ({ address: "", disabled: false, ...point })),
});

const newChannel = (
  key: channel.Key,
  ...uses: channel.Use[]
): Problem.Records["channels"][number] => ({ key, name: `channel_${key}`, uses });

const fromTask = (
  key: channel.Key,
  points?: Partial<channel.Point>[],
): Problem.Records["channels"][number] =>
  newChannel(key, writtenBy(task.resourceID(TASK), points));

const newCalculation = (
  props: Partial<calculation.Calculation> = {},
): Problem.Records["calculations"][number] => ({
  key: CALCULATION,
  output: 1,
  reads: [2],
  ...props,
});

const CONNECTED: Problem.Records["connection"] = {
  variant: "success",
  message: "Connected",
  description: "",
};

const resolve = (
  reports: Record<string, Node.Indicator.Report>,
  records: Partial<Problem.Records> = {},
): Problem.Cause[] =>
  Problem.resolve(Object.entries(reports), {
    connection: CONNECTED,
    channels: [],
    calculations: [],
    tasks: [],
    racks: [],
    ...records,
  });

const STALE = { a: report({ stale: [1] }) };

describe("Problem.resolve", () => {
  it("should give no cause for a symbol with no problem", () => {
    expect(resolve({ a: report() })).toEqual([]);
  });

  describe("connection", () => {
    it("should give one cause for every symbol while the Core is away", () => {
      const { variant, message, description } = connection.DEFAULT_STATUS;
      const causes = resolve(
        { a: report({ stale: [1] }), b: report({ deleted: true }), c: report() },
        { connection: { variant, message, description } },
      );
      expect(causes).toHaveLength(1);
      expect(causes[0]).toMatchObject({ source: "Core", message: "Disconnected" });
      expect(causes[0].symbols.map(({ key }) => key)).toEqual(["a", "b"]);
    });

    it("should not blame a connection that works with a warning", () => {
      const [cause] = resolve(STALE, {
        connection: { ...CONNECTED, variant: "warning" },
      });
      expect(cause.message).toEqual("No new data");
    });
  });

  it("should put deleted channels in one cause", () => {
    const causes = resolve({
      a: report({ deleted: true }),
      b: report({ deleted: true }),
    });
    expect(causes).toHaveLength(1);
    expect(causes[0]).toMatchObject({ kind: "setup", message: "Deleted channel" });
    expect(causes[0].symbols).toHaveLength(2);
    expect(causes[0].opens).toBeUndefined();
  });

  it("should not list a symbol twice when its one channel is deleted", () => {
    const causes = resolve({ a: report({ deleted: true, stale: [1] }) });
    expect(causes.map(({ message }) => message)).toEqual(["Deleted channel"]);
  });

  it("should tell a live value with no state from a channel with no data", () => {
    const causes = resolve({
      a: report({ unmatched: [1] }),
      b: report({ missing: [2] }),
    });
    expect(causes.map(({ message }) => message)).toEqual([
      "Unknown value",
      "No data yet",
    ]);
  });

  it("should not blame the task of a channel that the client could not load", () => {
    const causes = resolve(
      { a: report({ unreadable: [1] }) },
      { channels: [fromTask(1)], tasks: [newTask()] },
    );
    expect(causes).toHaveLength(1);
    expect(causes[0]).toMatchObject({
      kind: "failed",
      message: "Failed to load channel",
    });
    expect(causes[0].source).toBeUndefined();
    expect(causes[0].opens).toBeUndefined();
  });

  describe("tasks", () => {
    it("should give the error of the task and open it", () => {
      const failed = newTask({
        status: taskStatus(false, {
          variant: "error",
          message: "Lost connection to Fuel side T7",
          description: "Check its power and its cable.",
        }),
      });
      const causes = resolve(
        { a: report({ stale: [1] }), b: report({ stale: [2] }) },
        { channels: [fromTask(1), fromTask(2)], tasks: [failed] },
      );
      expect(causes).toEqual([
        {
          key: `task:${TASK}`,
          kind: "failed",
          source: "Fuel sensors",
          message: "Lost connection to Fuel side T7",
          description: "Check its power and its cable.",
          opens: task.resourceID(TASK),
          symbols: [
            { key: "a", name: "PT-101" },
            { key: "b", name: "PT-101" },
          ],
        },
      ]);
    });

    it("should say what to do about a task that is stopped", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask({ status: taskStatus(false) })],
      });
      expect(cause).toMatchObject({
        message: "Task stopped",
        description: "Start it to get data.",
      });
    });

    it("should not ask to start a task that is starting", () => {
      const starting = taskStatus(false, { variant: "loading", message: "Starting" });
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask({ status: starting })],
      });
      expect(cause).toMatchObject({ message: "Starting", description: "" });
    });

    it("should not blame a task while another one works", () => {
      const channels = [
        newChannel(
          1,
          writtenBy(task.resourceID(TASK)),
          writtenBy(task.resourceID(OTHER_TASK)),
        ),
      ];
      const tasks = [
        newTask({ status: taskStatus(false, { variant: "error", message: "Failed" }) }),
        newTask({ key: OTHER_TASK, name: "Spare" }),
      ];
      const [cause] = resolve(STALE, { channels, tasks });
      expect(cause).toMatchObject({ source: "Spare", message: "No new data" });
    });

    it("should show the warning of a task that runs", () => {
      const warning = taskStatus(true, {
        variant: "warning",
        message: "One port has no signal",
        description: "Check the port.",
      });
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask({ status: warning })],
      });
      expect(cause).toMatchObject({
        kind: "stale",
        source: "Fuel sensors",
        message: "One port has no signal",
        description: "Check the port.",
      });
    });

    it("should ignore a task that only reads the channel", () => {
      const use: channel.Use = {
        ...writtenBy(task.resourceID(TASK)),
        direction: "read",
      };
      const [cause] = resolve(STALE, {
        channels: [newChannel(1, use)],
        tasks: [newTask({ status: taskStatus(false) })],
      });
      expect(cause.source).toBeUndefined();
    });

    it("should tell a channel that every place in the task skips", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1, [{ disabled: true }, { disabled: true }])],
        tasks: [newTask()],
      });
      expect(cause).toMatchObject({ kind: "setup", message: "Channel disabled" });
    });

    it("should not call a channel disabled while one place reads it", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1, [{ disabled: true }, { disabled: false }])],
        tasks: [newTask()],
      });
      expect(cause.message).toEqual("No new data");
    });

    it("should tell a task that runs an older config", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask({ configHash: "edited" })],
      });
      expect(cause).toMatchObject({ kind: "setup", message: "Changes not deployed" });
    });
  });

  describe("racks", () => {
    const stopped = { status: taskStatus(false) };

    it("should name the Driver of a task that cannot run without it", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask(stopped)],
        racks: [newRack(false)],
      });
      expect(cause).toMatchObject({
        source: "Test stand Driver",
        message: "Driver not running",
        description: "Check that the Driver is running.",
        opens: task.resourceID(TASK),
      });
    });

    it("should put every task of a lost Driver in one cause that opens none", () => {
      const causes = resolve(
        { a: report({ stale: [1] }), b: report({ stale: [2] }) },
        {
          channels: [
            fromTask(1),
            newChannel(2, writtenBy(task.resourceID(OTHER_TASK))),
          ],
          tasks: [newTask(stopped), newTask({ ...stopped, key: OTHER_TASK })],
          racks: [newRack(false)],
        },
      );
      expect(causes).toHaveLength(1);
      expect(causes[0].symbols).toHaveLength(2);
      expect(causes[0].opens).toBeUndefined();
    });

    it("should name the task when its Driver runs", () => {
      const [cause] = resolve(STALE, {
        channels: [fromTask(1)],
        tasks: [newTask(stopped)],
        racks: [newRack(true)],
      });
      expect(cause.source).toEqual("Fuel sensors");
    });
  });

  describe("calculations", () => {
    const failed = status.create({
      variant: "error" as const,
      message: "Division by zero",
      description: "Line 1.",
    });

    it("should give the error of the calculation and open its channel", () => {
      const [cause] = resolve(STALE, {
        channels: [newChannel(1)],
        calculations: [newCalculation({ status: failed })],
      });
      expect(cause).toMatchObject({
        source: "channel_1",
        message: "Division by zero",
        opens: channel.resourceID(1),
      });
    });

    it("should follow a calculation to the task of its input", () => {
      const causes = resolve(
        { a: report({ stale: [1] }), b: report({ stale: [2] }) },
        {
          channels: [newChannel(1), fromTask(2)],
          calculations: [newCalculation()],
          tasks: [newTask({ status: taskStatus(false) })],
        },
      );
      expect(causes).toHaveLength(1);
      expect(causes[0].source).toEqual("Fuel sensors");
      expect(causes[0].symbols).toEqual([
        {
          key: "a",
          name: "PT-101",
          via: "channel_1 is calculated from channel_2.",
        },
        { key: "b", name: "PT-101" },
      ]);
    });

    it("should follow a calculation one level only", () => {
      const [cause] = resolve(STALE, {
        channels: [newChannel(1), newChannel(2)],
        calculations: [newCalculation()],
      });
      expect(cause.source).toBeUndefined();
      expect(cause.message).toEqual("No new data");
    });
  });

  describe("unknown", () => {
    it("should never say that nothing writes a channel", () => {
      const [cause] = resolve(STALE, { channels: [newChannel(1)] });
      expect(cause).toMatchObject({
        message: "No new data",
        description: "No task or calculation reports a problem with the channel.",
      });
      expect(cause.opens).toBeUndefined();
    });

    it("should fall back when the user may not read the task", () => {
      const [cause] = resolve(STALE, { channels: [fromTask(1)], tasks: [] });
      expect(cause.source).toBeUndefined();
      expect(cause.message).toEqual("No new data");
    });

    it("should open the Arc automation that writes the channel", () => {
      const id: resource.ID = { type: "arc", key: ARC };
      const [cause] = resolve(STALE, { channels: [newChannel(1, writtenBy(id))] });
      expect(cause.opens).toEqual(id);
      expect(cause.description).toEqual("An Arc automation writes the channel.");
    });

    it("should share one cause, last in the list", () => {
      const causes = resolve(
        {
          a: report({ missing: [1] }),
          b: report({ stale: [2] }),
          c: report({ stale: [3] }),
        },
        {
          channels: [newChannel(1), newChannel(2), fromTask(3)],
          tasks: [newTask({ status: taskStatus(false) })],
        },
      );
      expect(causes.map(({ message }) => message)).toEqual([
        "Task stopped",
        "No new data",
      ]);
      expect(causes[1]).toMatchObject({ kind: "stale" });
      expect(causes[1].symbols).toHaveLength(2);
    });
  });

  describe("symbols", () => {
    it("should list a symbol in each of its causes", () => {
      const causes = resolve(
        { a: report({ deleted: true, stale: [2] }) },
        { channels: [newChannel(2)] },
      );
      expect(causes).toHaveLength(2);
      expect(causes.every(({ symbols }) => symbols[0].key === "a")).toBe(true);
    });

    it("should count a symbol once when two of its channels share a cause", () => {
      const [cause] = resolve({ a: report({ stale: [1, 2] }) });
      expect(cause.symbols).toHaveLength(1);
    });

    it("should name a symbol with no drawn name after its channel", () => {
      const [cause] = resolve(
        { a: report({ name: "", stale: [1] }) },
        { channels: [newChannel(1)] },
      );
      expect(cause.symbols[0].name).toEqual("channel_1");
    });

    it("should list the symbols of a cause before its pipes", () => {
      const [cause] = resolve({
        line: report({ name: "", pipe: "p", stale: [1] }),
        a: report({ stale: [1] }),
      });
      expect(cause.symbols.map(({ key }) => key)).toEqual(["a", "line"]);
    });
  });

  describe("pipes", () => {
    const line = (pipe: string, ch: channel.Key): Node.Indicator.Report =>
      report({ name: "", pipe, stale: [ch] });

    it("should count the lines of one pipe as one symbol", () => {
      const [cause] = resolve({
        a: report({ stale: [1] }),
        x: line("p", 1),
        y: line("p", 1),
        z: line("q", 1),
      });
      expect(cause.symbols).toHaveLength(4);
      expect(Problem.countSymbols(cause)).toBe(3);
    });

    it("should put a cause of two symbols before one of a pipe with three lines", () => {
      const causes = resolve(
        {
          x: line("p", 1),
          y: line("p", 1),
          z: line("p", 1),
          a: report({ stale: [2] }),
          b: report({ stale: [2] }),
        },
        {
          channels: [
            fromTask(1),
            newChannel(2, writtenBy(task.resourceID(OTHER_TASK))),
          ],
          tasks: [
            newTask({ status: taskStatus(false, { variant: "error" }) }),
            newTask({
              key: OTHER_TASK,
              name: "LOX sensors",
              status: taskStatus(false, { variant: "error" }),
            }),
          ],
        },
      );
      expect(causes.map(({ source }) => source)).toEqual([
        "LOX sensors",
        "Fuel sensors",
      ]);
    });
  });
});
