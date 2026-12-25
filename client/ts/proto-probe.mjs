// Prototype probe for SY-8165: a write that expires, through a proxy that goes silent.
import net from "node:net";
import { setTimeout as sleep } from "node:timers/promises";

import { Synnax } from "@synnaxlabs/client";
import { TimeSpan } from "@synnaxlabs/x";

const CORE = Number(process.argv[2]);
let stalled = false;
let delay = 0;
const flushes = new Set();
const pump = (src, dst) => {
  const line = [];
  const flush = () => {
    while (!stalled && line.length > 0 && line[0][0] <= Date.now())
      dst.write(line.shift()[1]);
    if (!stalled && line.length > 0) setTimeout(flush, line[0][0] - Date.now() + 1);
  };
  flushes.add(flush);
  src.on("data", (d) => {
    line.push([Date.now() + delay, d]);
    flush();
  });
  src.on("error", () => {});
};
const proxy = net.createServer((a) => {
  const b = net.connect(CORE, "localhost");
  pump(a, b);
  pump(b, a);
});
await new Promise((r) => proxy.listen(0, "127.0.0.1", r));
const args = { username: "synnax", password: "synnax-test-password", insecure: true };
const far = new Synnax({ host: "127.0.0.1", port: proxy.address().port, ...args });
const near = new Synnax({ host: "localhost", port: CORE, ...args });
const ch = await near.channels.create({
  name: `expiry_${Date.now()}`,
  dataType: "float64",
});
const streamer = await near.openStreamer([ch.key]);
const arrivals = [];
(async () => {
  for await (const fr of streamer)
    for (const v of fr.get(ch.key)) arrivals.push([Number(v), performance.now()]);
})().catch(() => {});
const limit = TimeSpan.seconds(5);
let value = 0;
const press = async (name, { stall = 0, presses = [0] }) => {
  const writer = await far.openWriter({
    channels: [ch.key],
    timeGroups: [[ch.key]],
    arrivalTimed: true,
  });
  await sleep(500);
  arrivals.length = 0;
  const start = performance.now();
  if (stall > 0) stalled = true;
  const results = presses.map(async (at) => {
    await sleep(at * 1000);
    const v = ++value;
    const t = performance.now();
    const res = await writer
      .writeFresh(ch.key, v, t, limit)
      .catch((e) => e.constructor.name);
    return { v, at, res, replyAfter: +((performance.now() - t) / 1000).toFixed(2) };
  });
  if (stall > 0) {
    await sleep(stall * 1000);
    stalled = false;
    flushes.forEach((f) => f());
  }
  const out = await Promise.all(results);
  await sleep(1000);
  console.log(
    name,
    JSON.stringify(out),
    "streamed",
    JSON.stringify(arrivals.map(([v, t]) => [v, +((t - start) / 1000).toFixed(2)])),
  );
  await writer.close().catch(() => {});
};
await press("link up", {});
for (let i = 0; i < 3; i++) await press("silent 4 s", { stall: 4 });
for (let i = 0; i < 3; i++)
  await press("silent 6 s, presses at 0 s and 3 s", { stall: 6, presses: [0, 3] });
for (let i = 0; i < 3; i++) await press("silent 22 s", { stall: 22 });
delay = 150;
await press("300 ms round trip", { presses: [0, 0.25] });
process.exit(0);
