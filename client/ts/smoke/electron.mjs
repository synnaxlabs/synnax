// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The Electron main process. It checks that the client gets Unreachable from a closed
// port in the main process, which uses the Node.js path, and in three renderers, which
// use the browser path. In each renderer, it also checks that the client rejects caCert
// and does not read SYNNAX_CLIENT_CA_CERT. Only the renderer with nodeIntegration and
// no contextIsolation has process.versions.node and process.env.

import { createServer } from "node:net";
import { join } from "node:path";

import { app, BrowserWindow } from "electron";

import { checkUnreachable } from "./unreachable.mjs";

const closedPort = async () => {
  const server = createServer();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  await new Promise((resolve) => server.close(resolve));
  return port;
};

const RENDERERS = {
  default: { nodeIntegration: false },
  nodeIntegration: { nodeIntegration: true, contextIsolation: false },
  contextIsolation: { nodeIntegration: true, contextIsolation: true },
};

const run = async () => {
  const port = await closedPort();
  console.log(
    `Electron ${process.versions.electron}, Node.js ${process.versions.node}`,
  );
  await checkUnreachable(port);
  console.log("main: ok");
  // A renderer starts with the environment of the main process.
  process.env.SYNNAX_CLIENT_CA_CERT = join(import.meta.dirname, "missing-ca.pem");
  await app.whenReady();
  // Electron quits when its last window closes, unless the app handles the event.
  app.on("window-all-closed", () => {});
  for (const [name, webPreferences] of Object.entries(RENDERERS)) {
    const window = new BrowserWindow({ show: false, webPreferences });
    try {
      await window.loadFile(join(import.meta.dirname, "electron.html"));
      await window.webContents.executeJavaScript(`smoke.checkUnreachable(${port})`);
      const node = webPreferences.nodeIntegration && !webPreferences.contextIsolation;
      await window.webContents.executeJavaScript(`smoke.checkBrowser(${node})`);
      console.log(`${name} renderer: ok`);
    } finally {
      window.destroy();
    }
  }
};

run().then(
  () => app.exit(0),
  (err) => {
    console.error(err);
    app.exit(1);
  },
);
