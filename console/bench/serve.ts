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
import path from "node:path";

import type { Core } from "../scripts/coreURL.ts";

const TYPES: Record<string, string> = {
  ".css": "text/css",
  ".html": "text/html",
  ".js": "text/javascript",
  ".json": "application/json",
  ".svg": "image/svg+xml",
  ".ttf": "font/ttf",
  ".wasm": "application/wasm",
  ".woff2": "font/woff2",
};

const fileOf = (dir: string, url: string): string | null => {
  const { pathname } = new URL(url, "http://localhost");
  const file = path.join(dir, pathname === "/" ? "index.html" : pathname);
  if (!file.startsWith(dir + path.sep)) return null;
  return fs.statSync(file, { throwIfNoEntry: false })?.isFile() === true ? file : null;
};

/**
 * Serves a Console build and passes every other request to the Core, as a Core that
 * embeds the build does. A browser Console connects to the origin of its page.
 */
export const serve = async (dir: string, core: Core): Promise<http.Server> => {
  const { host, port } = core;
  const server = http.createServer((req, res) => {
    const file = fileOf(dir, req.url ?? "/");
    if (file != null) {
      const type = TYPES[path.extname(file)] ?? "application/octet-stream";
      res.writeHead(200, { "Content-Type": type });
      fs.createReadStream(file).pipe(res);
      return;
    }
    const { method, url, headers } = req;
    const forward = http.request(
      { host, port, method, path: url, headers },
      (answer) => {
        res.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.pipe(res);
      },
    );
    forward.on("error", (err) => res.destroy(err));
    req.pipe(forward);
  });
  server.on("upgrade", (req, socket, head) => {
    const upstream = net.connect(port, host, () => {
      const lines = [`${req.method} ${req.url} HTTP/1.1`];
      for (let i = 0; i < req.rawHeaders.length; i += 2)
        lines.push(`${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}`);
      upstream.write(`${lines.join("\r\n")}\r\n\r\n`);
      upstream.write(head);
      socket.pipe(upstream).pipe(socket);
    });
    upstream.on("error", () => socket.destroy());
    socket.on("error", () => upstream.destroy());
  });
  await new Promise<void>((resolve) => server.listen(0, "localhost", resolve));
  return server;
};
