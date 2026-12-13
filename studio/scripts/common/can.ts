// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { spawn } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";

import type { Locator } from "playwright";

import type { capture } from "@/index";

import type { Device } from "./bus";
import { add, addField, details, type FieldSet, newMessage } from "./icd";
import type { Connection } from "./server";
import { choose, setText } from "./task";

/**
 * The integration of the CAN videos. Only a Linux Driver runs it, so the CAN videos
 * record on Linux, with a virtual interface that is up:
 * `sudo ip link add dev vcan0 type vcan && sudo ip link set vcan0 up`.
 */
export const INTEGRATIONS = ["can"];

/** The virtual interface that the task videos read and write. */
const VCAN = "vcan0";

/** The engine bus of the CAN docs, on the interface that the docs name. */
export const ENGINE: Connection = {
  command: "Connect CAN bus",
  title: "CAN bus",
  name: "Engine",
  treePrefix: "can_bus:",
  fill: async (session, modal) => {
    await setText(session, modal, "Interface", "can0");
  },
};

/**
 * The Python code of the engine. It sends the EEC1 frame of the read docs on VCAN 100
 * times a second, with an engine speed near 1500 rpm in bits 24 to 39 at 0.125 rpm/bit.
 */
const ENGINE_PROGRAM =
  "import math, socket, struct, time\n" +
  "s = socket.socket(socket.AF_CAN, socket.SOCK_RAW, socket.CAN_RAW)\n" +
  `s.bind(("${VCAN}",))\n` +
  "i = 0\n" +
  "while True:\n" +
  "    data = bytearray(8)\n" +
  "    rpm = 1500 + 300 * math.sin(i / 100)\n" +
  '    struct.pack_into("<H", data, 3, int(rpm / 0.125))\n' +
  "    s.send(struct.pack(\n" +
  '        "=IB3x8s", 0x0CF00400 | socket.CAN_EFF_FLAG, 8, bytes(data)\n' +
  "    ))\n" +
  "    i += 1\n" +
  "    time.sleep(0.01)\n";

/** IFF_UP is the flag of an interface that is up, in `/sys/class/net/<if>/flags`. */
const IFF_UP = 0x1;

/** requireVCAN throws when VCAN is missing or down, with the commands that fix it. */
const requireVCAN = (): void => {
  const flags = `/sys/class/net/${VCAN}/flags`;
  if (!existsSync(flags))
    throw new Error(
      `${VCAN} is missing: run sudo ip link add dev ${VCAN} type vcan && ` +
        `sudo ip link set ${VCAN} up`,
    );
  if ((Number.parseInt(readFileSync(flags, "utf8"), 16) & IFF_UP) === 0)
    throw new Error(`${VCAN} is down: run sudo ip link set ${VCAN} up`);
};

/**
 * startSimulator runs a simulator program. Its stop throws when the program failed to
 * start or exited before the stop, so a shot never passes with no simulated data.
 * `closed` resolves when the program's process closes.
 */
export const startSimulator = (
  command: string,
  args: string[],
): { stop: () => Promise<void>; closed: Promise<void> } => {
  const sim = spawn(command, args, { stdio: ["ignore", "ignore", "pipe"] });
  let stderr = "";
  sim.stderr.on("data", (chunk: Buffer) => (stderr += chunk.toString()));
  let failure: Error | null = null;
  sim.on("error", (err) => (failure = err));
  let stopping = false;
  const exited = new Promise<void>((resolve) =>
    sim.once("close", (code, signal) => {
      if (!stopping && failure == null)
        failure = new Error(
          `${command} exited early with ${code ?? signal}: ${stderr.trim()}`,
        );
      resolve();
    }),
  );
  return {
    closed: exited,
    stop: async () => {
      stopping = true;
      if (sim.exitCode == null && sim.signalCode == null && failure == null) {
        sim.kill("SIGTERM");
        await exited;
      }
      if (failure != null) throw failure;
    },
  };
};

/**
 * canBus returns a bus on VCAN. With `engine`, a simulated engine sends frames on the
 * bus while the shot records.
 */
export const canBus = (name: string, { engine = false } = {}): Device => ({
  make: "can",
  name,
  treePrefix: "can_bus:",
  start: async () => {
    requireVCAN();
    const sim = engine ? startSimulator("python3", ["-c", ENGINE_PROGRAM]) : null;
    return {
      create: async (client, rack) => {
        await client.can.buses.create({
          rack,
          name,
          adapter: { backend: "socketcan", interface: VCAN },
          bitrate: 500000,
        });
      },
      stop: async () => await sim?.stop(),
    };
  },
});

/**
 * canMessage adds an entry or target with the `add` label, gives it a new binary
 * message with the CAN ID `id`, and adds one field.
 */
export const canMessage =
  ({
    add: label,
    id,
    extended = false,
    field,
    set,
  }: {
    add: string;
    id: string;
    extended?: boolean;
    field: string;
    set: FieldSet;
  }) =>
  async (session: capture.CaptureSession, form: Locator): Promise<void> => {
    await add(session, form, label);
    await newMessage(session, form, "binary");
    const pane = details(form);
    await choose(session, pane, "Identifier", "CAN");
    await setText(session, pane, "ID", id);
    if (extended)
      await session.click(pane.getByText("Extended ID", { exact: true }).first(), {
        text: true,
      });
    await session.hold(600);
    await addField(session, form, field, set);
  };
