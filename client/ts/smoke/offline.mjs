// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";

import { APIKeyUnavailableError, Synnax, TimeSpan } from "@synnaxlabs/client";
import { Unreachable } from "@synnaxlabs/freighter";

// offline.sh sets SMOKE_HOME as the home folder, so the test never writes to the real
// one.
const home = os.homedir();
if (path.resolve(home) !== path.resolve(process.env.SMOKE_HOME ?? ""))
  throw new Error(`The home folder is ${home}, not SMOKE_HOME`);
const windows = process.platform === "win32";
const retry = { maxRetries: 0 };
const timeout = TimeSpan.seconds(30);

const closedPort = async () => {
  const server = net.createServer();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  await new Promise((resolve) => server.close(resolve));
  return port;
};

const connectError = async (client) => {
  try {
    await client.connection.connect(timeout);
  } catch (e) {
    return e;
  } finally {
    await client.close();
  }
  throw new Error("The client connected");
};

const port = await closedPort();
const err = await connectError(
  new Synnax({
    host: "127.0.0.1",
    port,
    insecure: true,
    username: "synnax",
    password: "seldon",
    retry,
  }),
);
if (!Unreachable.matches(err))
  throw new Error("The connect did not fail", { cause: err });
console.log("A connect to a closed port fails with Unreachable");

// The Core reads the key that Synnax Desktop gives from the login request, so a server
// that records each request body shows the key the client loaded.
const bodies = [];
const core = http.createServer((req, res) => {
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    bodies.push(Buffer.concat(chunks).toString("latin1"));
    res.writeHead(500).end();
  });
});
await new Promise((resolve) => core.listen(0, "127.0.0.1", resolve));
const corePort = core.address().port;

// Windows cannot spawn a script with no shell, so its helper is a system program with
// output the test can predict.
let helper;
let key;
if (windows) {
  helper = path.join(
    process.env.SystemRoot ?? "C:\\Windows",
    "System32",
    "hostname.exe",
  );
  key = os.hostname();
} else {
  helper = path.join(home, "key-helper");
  key = "smoke-key";
  fs.writeFileSync(helper, `#!/bin/sh\necho ${key}\n`, { mode: 0o755 });
}

const writeDesktop = (file, props) => {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  const desktop = { host: "127.0.0.1", insecure: true, api_key_helper: helper };
  fs.writeFileSync(file, JSON.stringify({ ...desktop, ...props }));
};

const checkDesktop = async (want, file) => {
  bodies.length = 0;
  const client = new Synnax({ retry });
  const { host, port } = client.params;
  if (host !== "127.0.0.1" || Number(port) !== want)
    throw new Error(`Found ${host}:${port}, not 127.0.0.1:${want} from ${file}`);
  await connectError(client);
  const sent = bodies.some((b) => b.toLowerCase().includes(key.toLowerCase()));
  if (!sent) throw new Error(`The client did not send the key from ${file}`);
  console.log(`Found Synnax Desktop at ${file}`);
};

// Every Synnax Desktop writes the legacy file in ~/.synnax.
const legacy = path.join(home, ".synnax", "desktop.json");
writeDesktop(legacy, { port: corePort });
await checkDesktop(corePort, legacy);

// The file in the config folder of the OS is newer, so the client reads it.
const config = windows
  ? path.join(home, "AppData", "Local", "Synnax")
  : process.platform === "darwin"
    ? path.join(home, "Library", "Application Support", "Synnax")
    : path.join(process.env.XDG_CONFIG_HOME || path.join(home, ".config"), "synnax");
const current = path.join(config, "desktop.json");
writeDesktop(current, { port: corePort, secure: false, insecure: undefined });
writeDesktop(legacy, { port: await closedPort() });
const old = new Date(Date.now() - 60_000);
fs.utimesSync(legacy, old, old);
await checkDesktop(corePort, current);

// A helper that is gone fails the login with an APIKeyUnavailableError.
writeDesktop(current, { port: corePort, api_key_helper: path.join(home, "missing") });
const missing = await connectError(new Synnax({ retry }));
if (!APIKeyUnavailableError.matches(missing))
  throw new Error("A missing key helper did not fail the login", { cause: missing });
console.log("A missing key helper fails the login");

await new Promise((resolve) => core.close(resolve));
