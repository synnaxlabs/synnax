// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { spawn } from "node:child_process";
import dgram from "node:dgram";
import { once } from "node:events";
import { lstatSync } from "node:fs";
import { rm } from "node:fs/promises";
import path from "node:path";

import { breaker, TimeSpan } from "@synnaxlabs/x";

import { portInUse } from "@/fixtures/core";

const CLIENT_PY = path.resolve(import.meta.dirname, "../../../client/py");
const CORE = path.resolve(import.meta.dirname, "../../../core");
/** The fake servers that run as Go programs in the core module. */
const GO_MAINS = { kafka: "./cmd/studio/kafka", sift: "./cmd/studio/sift" };

const READY_TIMEOUT_MS = 30_000;

/** Long enough for the first `go run` of a Go server to compile. */
const GO_READY_TIMEOUT_MS = 180_000;

const STOP_TIMEOUT_MS = 10_000;

const POLL_MS = 200;

/** The Python code that runs each server from `client/py/examples`. */
const PROGRAMS = {
  mqtt: (host: string, port: number) =>
    "import asyncio\n" +
    "from examples.mqtt_sim.server import run_server\n" +
    `asyncio.run(run_server("${host}", ${port}))`,
  modbus: (host: string, port: number) =>
    "import asyncio\n" +
    "from examples.modbus.server import run_server\n" +
    `asyncio.run(run_server("${host}", ${port}))`,
  opcua: (host: string, port: number) =>
    "import asyncio\n" +
    "from examples.opcua.sim import run_server\n" +
    `asyncio.run(run_server(endpoint="opc.tcp://${host}:${port}"))`,
  // The certificate shows on screen and names the machine, so the server makes a new
  // one with a fixed host name instead of reusing the one the examples keep.
  "opcua-encrypted": (host: string, port: number) =>
    "import asyncio, socket, tempfile\n" +
    "from pathlib import Path\n" +
    "from examples.opcua import sim\n" +
    'socket.gethostname = lambda: "opcua-server"\n' +
    "sim.CERT_DIR = Path(tempfile.mkdtemp())\n" +
    `asyncio.run(sim.run_server(endpoint="opc.tcp://${host}:${port}", encrypted=True))`,
  http: (host: string, port: number) =>
    "from examples.http_sim.server import run_server\n" +
    `run_server("${host}", ${port})`,
  // The gas analyzer of the TCP docs sends a line such as "O2=20.9,CO2=0.04" each
  // second.
  tcp: (host: string, port: number) =>
    "import asyncio, math\n" +
    "from examples.tcp_sim import server\n" +
    "server.reading = lambda i, rate: (\n" +
    '    f"O2={20.9 + 0.1 * math.sin(i / rate):.1f},"\n' +
    '    f"CO2={0.04 + 0.01 * math.cos(i / rate):.2f}\\r\\n"\n' +
    ").encode()\n" +
    `asyncio.run(server.run_server("${host}", ${port}, 1, "/dev/null"))`,
};

/**
 * The Python code of the serial server. It acts as the scale of the serial docs, which
 * sends a line such as "12.47,g" ten times a second.
 */
const serialProgram = (link: string): string =>
  "import asyncio, math\n" +
  "from examples.serial_sim import server\n" +
  "server.reading = lambda i, rate: (\n" +
  '    f"{12.47 + 0.05 * math.sin(i / rate):.2f},g\\n"\n' +
  ").encode()\n" +
  `asyncio.run(server.run_server("${link}", 10, "/dev/null"))`;

/**
 * The Python code of the UDP server. It acts as the flow controller of the UDP docs,
 * which sends a little-endian float32 flow and float32 pressure 100 times a second.
 */
const udpProgram = (host: string, port: number, peerPort: number): string =>
  "import asyncio, math, struct\n" +
  "from examples.udp_sim import server\n" +
  "server.reading = lambda i, rate: struct.pack(\n" +
  '    "<ff", 12.5 + 0.5 * math.sin(i / rate), 101.3 + 0.8 * math.cos(i / rate)\n' +
  ")\n" +
  `asyncio.run(server.run_server(("${host}", ${port}), ("${host}", ${peerPort}), ` +
  '100, "/dev/null"))';

/** A serial device on a pseudo-terminal. POSIX only. */
export interface SerialSimulatorOptions {
  protocol: "serial";
  /** Path of the link to the terminal, which a client opens as its port. */
  path: string;
}

/** A device that sends datagrams to a peer and takes datagrams on its own port. */
export interface UDPSimulatorOptions {
  protocol: "udp";
  /** Port the server takes datagrams on. */
  port: number;
  /** Port the server sends its datagrams to. */
  peerPort: number;
  /** Address of the server and its peer. Defaults to 127.0.0.1. */
  host?: string;
}

/** A server that listens for TCP connections. */
export interface TCPSimulatorOptions {
  /** The protocol of the server. */
  protocol: keyof typeof PROGRAMS | keyof typeof GO_MAINS;
  /** Port the server listens on. */
  port: number;
  /** Address the server listens on. Defaults to 127.0.0.1. */
  host?: string;
}

export type SimulatorOptions =
  SerialSimulatorOptions | UDPSimulatorOptions | TCPSimulatorOptions;

export interface SimulatorFixture {
  /** Stops the server. */
  stop: () => Promise<void>;
}

const DEFAULT_HOST = "127.0.0.1";

/** udpPortInUse returns true when a socket holds the local UDP port. */
const udpPortInUse = async (port: number, host: string): Promise<boolean> =>
  await new Promise((resolve, reject) => {
    const socket = dgram.createSocket("udp4");
    socket.once("error", (err: NodeJS.ErrnoException) => {
      socket.close();
      if (err.code === "EADDRINUSE") resolve(true);
      else reject(err);
    });
    socket.bind(port, host, () => socket.close(() => resolve(false)));
  });

/** linkExists returns true when a link or a file is at the path, even a broken link. */
const linkExists = (file: string): boolean =>
  lstatSync(file, { throwIfNoEntry: false }) != null;

/** holds returns true when the server of opts holds its address. */
const holds = async (opts: SimulatorOptions): Promise<boolean> => {
  if (opts.protocol === "serial") return linkExists(opts.path);
  if (opts.protocol === "udp")
    return await udpPortInUse(opts.port, opts.host ?? DEFAULT_HOST);
  return await portInUse(opts.port);
};

/** pythonOf returns the Python code that runs the server of opts. */
const pythonOf = (opts: SimulatorOptions): string => {
  if (opts.protocol === "serial") return serialProgram(opts.path);
  const host = opts.host ?? DEFAULT_HOST;
  if (opts.protocol === "udp") return udpProgram(host, opts.port, opts.peerPort);
  if (opts.protocol === "kafka" || opts.protocol === "sift")
    throw new Error(`${opts.protocol} server is not a Python program`);
  return PROGRAMS[opts.protocol](host, opts.port);
};

/**
 * simulator runs a device server from the Python client examples, the same servers the
 * driver integration tests use, so the real Driver connects to it and reads its values.
 * A Kafka or Sift server is the Go fake in `core/cmd/studio`. Refuses to start if the
 * port is in use. A serial server replaces the link of an earlier one.
 */
export const simulator = async (opts: SimulatorOptions): Promise<SimulatorFixture> => {
  const { protocol } = opts;
  const address = protocol === "serial" ? opts.path : `port ${opts.port}`;
  if (protocol === "serial") await rm(opts.path, { force: true });
  else if (await holds(opts)) throw new Error(`${address} is already in use`);
  const env = { ...process.env };
  delete env.VIRTUAL_ENV;
  const goMain = protocol === "kafka" || protocol === "sift";
  const [command, args, cwd]: [string, string[], string] = goMain
    ? ["go", ["run", GO_MAINS[protocol], `--port=${opts.port}`], CORE]
    : ["uv", ["run", "python", "-c", pythonOf(opts)], CLIENT_PY];
  const proc = spawn(command, args, { cwd, env, stdio: "ignore", detached: true });
  // A script that fails may not reach the stop.
  process.once("exit", () => {
    if (proc.pid != null && proc.exitCode == null && proc.signalCode == null)
      process.kill(-proc.pid, "SIGKILL");
  });
  const stop = async (): Promise<void> => {
    if (proc.exitCode != null || proc.pid == null) return;
    // uv and go run their programs as children, so signal the whole group.
    process.kill(-proc.pid, "SIGTERM");
    await once(proc, "exit");
    // A serial server leaves the link to its closed terminal.
    if (protocol === "serial") return await rm(opts.path, { force: true });
    // `go run` exits before the server it started closes its port.
    const closing = new breaker.Breaker({
      baseInterval: TimeSpan.milliseconds(POLL_MS),
      maxRetries: STOP_TIMEOUT_MS / POLL_MS,
    });
    while (await holds(opts))
      if (!(await closing.wait()))
        throw new Error(`${protocol} server did not close ${address} in time`);
  };
  const timeout = goMain ? GO_READY_TIMEOUT_MS : READY_TIMEOUT_MS;
  const ready = new breaker.Breaker({
    baseInterval: TimeSpan.milliseconds(POLL_MS),
    maxRetries: timeout / POLL_MS,
  });
  while (!(await holds(opts))) {
    if (proc.exitCode != null)
      throw new Error(`${protocol} server exited with code ${proc.exitCode}`);
    if (!(await ready.wait())) {
      await stop();
      throw new Error(`${protocol} server did not open ${address} in time`);
    }
  }
  return { stop };
};
