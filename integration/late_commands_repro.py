#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Counts the old commands that reach a valve after an outage or a stall (SY-8220 and
SY-8249). It is an investigation script, not a test: it prints one JSON line per try.

It starts a Core, two Drivers, and a Modbus valve of its own on free ports. Run it from
integration/ with SYNNAX_LICENSE_KEY set:

    uv run python late_commands_repro.py 3-driver --core-binary C --driver-binary D

Fields: old counts the commands more than 1 s old when they reached the valve, oldest is
the age of the oldest in seconds, and overtook counts the commands from before the
person's click that reached the valve after it.
"""

import argparse
import dataclasses
import json
import socket
import struct
import threading
import time
import traceback
from pathlib import Path

from examples.modbus import server as ex

import synnax as sy
from framework import cores, drivers, wait
from framework.models import SynnaxConnection
from framework.proxy import SeverableProxy
from synnax import modbus
from tests.driver.task import is_running

net = ex.net
ARGS = argparse.Namespace()
CLICK = 60000


class Valve:
    """A Modbus TCP server that logs each register write with its arrival time, and
    serves two counters on input registers 0 and 1."""

    def __init__(self):
        self.writes = []  # (ns, address, value)
        self.counts = [0, 0]
        self.sock = socket.create_server(("127.0.0.1", 0))
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self._accept, daemon=True).start()

    def _accept(self):
        while True:
            c, _ = self.sock.accept()
            c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            threading.Thread(target=self._serve, args=(c,), daemon=True).start()

    def _read(self, c, n):
        b = b""
        while len(b) < n:
            d = c.recv(n - len(b))
            if not d:
                raise OSError
            b += d
        return b

    def _serve(self, c):
        try:
            while True:
                tid, _, ln, unit = struct.unpack(">HHHB", self._read(c, 7))
                pdu = self._read(c, ln - 1)
                now = time.time_ns()
                fn = pdu[0]
                addr, arg = struct.unpack(">HH", pdu[1:5])
                if fn in (1, 2):
                    n = (arg + 7) // 8
                    out = bytes([fn, n]) + bytes(n)
                elif fn in (3, 4):
                    vals = []
                    for a in range(addr, addr + arg):
                        if fn == 4 and a < 2:
                            self.counts[a] = (self.counts[a] + 1) % 29000
                            vals.append(self.counts[a] + a * 30000)
                        else:
                            vals.append(0)
                    out = bytes([fn, 2 * arg]) + struct.pack(f">{arg}H", *vals)
                else:
                    if fn == 6:
                        self.writes.append((now, addr, arg))
                    elif fn == 16:
                        for i in range(arg):
                            v = struct.unpack(">H", pdu[6 + 2 * i : 8 + 2 * i])[0]
                            self.writes.append((now, addr + i, v))
                    out = pdu[:5]
                c.sendall(struct.pack(">HHHB", tid, 0, len(out) + 1, unit) + out)
        except OSError:
            c.close()


class NoQueueDriver(drivers.Process):
    """A Driver that cannot make its disk queue: a file holds the place of the folder."""

    def _launch(self):
        data = self._state / "data"
        data.mkdir(exist_ok=True)
        if not (data / "spool").exists():
            (data / "spool").write_text("in the way")
        super()._launch()


class World:
    def __init__(self, name):
        self.dir = ARGS.out / name
        self.dir.mkdir(parents=True, exist_ok=True)
        login = SynnaxConnection(password="synnax-test-password")
        self.core_p = cores.start_isolated(
            binary=ARGS.core_binary, login=login, log_path=self.dir / "core.log"
        )
        self.conn = self.core_p.core.connection
        self.c = self.conn.create_client()
        self.valve = Valve()
        self.drivers, self.proxies, self.racks = {}, {}, {}
        self.n = 0

    def driver(self, name, queue="ok"):
        proxy = SeverableProxy(target_port=self.conn.port)
        outage = None
        if queue == "full":
            outage = {"spool_min_free": 10**15}
        cls = NoQueueDriver if queue == "none" else drivers.Process
        sy.Timestamp.now()
        known = set(self.racks.values())
        p = cls(
            binary=ARGS.driver_binary,
            connection=dataclasses.replace(
                self.conn, server_address="127.0.0.1", port=proxy.port
            ),
            log_path=self.dir / f"driver-{name}.log",
            outage=outage,
        )
        self.drivers[name], self.proxies[name] = p, proxy

        def found():
            for r in self.c.racks.retrieve(embedded=False, include_status=True):
                s = r.status
                if (
                    r.key not in known
                    and s is not None
                    and s.details is not None
                    and s.details.running
                ):
                    return r.key
            return None

        key = sy.poll(found, timeout=60, interval=0.3)
        assert key is not None, f"driver {name} did not start"
        self.racks[name] = key
        return key

    def device(self, rack):
        return self.c.modbus.servers.create(
            modbus.server.Server(
                name=f"valve-{rack}",
                rack=rack,
                connection=modbus.server.TCPConnection(
                    address=net.Address(host="127.0.0.1", port=self.valve.port)
                ),
            )
        )

    def chan(self, name):
        return self.c.channels.create(name=name, data_type=sy.DataType.UINT16)

    def start(self, task):
        t0 = sy.Timestamp.now()
        task.execute_command("start") if not hasattr(task, "start") else task.start()
        return t0

    def write_task(self, rack, dev, ch, addr=10):
        t = self.c.tasks.configure(
            sy.modbus.WriteTask(
                name="valve_write",
                device=dev.key,
                channels=[
                    sy.modbus.HoldingRegisterWriteChannel(
                        channel=ch.key, address=addr, data_type="uint16"
                    )
                ],
            )
        )
        t.start()
        return t

    def read_task(self, dev, ch, addr):
        t = self.c.tasks.configure(
            sy.modbus.ReadTask(
                name=f"sensor_{addr}",
                device=dev.key,
                sample_rate=10 * sy.Rate.HZ,
                stream_rate=10 * sy.Rate.HZ,
                channels=[
                    sy.modbus.InputRegisterReadChannel(
                        channel=ch.key, address=addr, data_type="uint16"
                    )
                ],
            )
        )
        t.start()
        return t

    def arc(self, rack, source):
        a = self.c.arcs.create(name="auto", text=sy.Text(raw=source), mode="text")
        task = self.c.arcs.update_task(a.key, rack=rack)
        t0 = sy.Timestamp.now()
        task.execute_command("start")
        wait.task(self.c, task.key, is_running, since=t0, timeout=30)
        return task

    def flowing(self, n=10, timeout=30):
        start = len(self.valve.writes)
        ok = sy.poll(
            lambda: True if len(self.valve.writes) >= start + n else None,
            timeout=timeout,
            interval=0.1,
        )
        assert ok, "no commands reach the valve"

    def close(self):
        for p in self.drivers.values():
            try:
                p.stop()
            except Exception:
                traceback.print_exc()
        for p in self.proxies.values():
            p.close()
        cores.stop([self.core_p])


def one(
    w,
    *,
    proxy,
    cut,
    join,
    length,
    click_at,
    keep=False,
    cmd="cmd",
    sensors=(),
    task=None,
    settle=8.0,
):
    """One try: the fault for length seconds, a click at click_at seconds or None."""
    w.n += 1
    click = CLICK + w.n
    w.flowing()
    i0 = len(w.valve.writes)
    t0 = time.time_ns()
    h0 = sy.Timestamp.now() - 3 * sy.TimeSpan.SECOND
    getattr(proxy, cut)()
    writer = None
    clicked = None
    if click_at is not None:
        time.sleep(max(0, click_at - (time.time_ns() - t0) / 1e9))
        writer = w.c.open_writer(
            sy.Timestamp.now(), cmd, authorities=200, name="person", arrival_timed=True
        )
        clicked = time.time_ns()
        writer.write({cmd: click})
        if not keep:
            writer.close()
            writer = None
    time.sleep(max(0, length - (time.time_ns() - t0) / 1e9))
    getattr(proxy, join)()
    t1 = time.time_ns()
    time.sleep(settle)
    seen = w.valve.writes[i0:]
    if writer is not None:
        writer.close()
    time.sleep(3)  # let the disk queue reach the Core
    # The stamp of each value, from the record.
    stamps = {}
    window = sy.TimeRange(h0, sy.Timestamp.now())
    for name in (cmd, *sensors):
        fr = w.c.read(window, [name])
        if len(fr[name]):
            for t, v in zip(
                fr.time(name).to_numpy().astype("int64"),
                fr[name].to_numpy(),
                strict=False,
            ):
                stamps[int(v)] = int(t)
    click_seen = next((t for t, _, v in seen if v == click), None)
    old, over, unknown, during = [], [], 0, 0
    for t, _, v in seen:
        if v >= CLICK:
            continue
        s = stamps.get(v)
        if s is None:
            unknown += 1
            continue
        age = (t - s) / 1e9
        if t < t1:
            during += 1
        if age > 1.0:
            old.append(age)
        if click_seen is not None and t > click_seen and s < clicked:
            over.append(((clicked - s) / 1e9, age))
    cmds = [v for v, s in stamps.items() if v < CLICK and t0 <= s <= t1]
    st = None
    if task is not None:
        s = w.c.tasks.retrieve(task.key, include_status=True).status
        st = f"{s.variant}: {s.message}" if s else None
    return {
        "made_in_fault": len(cmds),
        "at_valve_in_fault": during,
        "old": len(old),
        "oldest": round(max(old), 1) if old else 0,
        "overtook": len(over),
        "overtook_behind": round(max(b for b, _ in over), 2) if over else 0,
        "overtook_age": round(max(a for _, a in over), 1) if over else 0,
        "click_at_valve": click_seen is not None,
        "unknown": unknown,
        "status": st,
    }


TICK = """
authority 100

func tick() {
    count u16 $= 0
    count = count + 1
    cmd = count
}

interval(200ms) -> tick()
"""

# A flow gives the command the time of the sample. A function body gives it the time now.
FLOW = "authority 100\n\nsensor -> cmd\n"
FLOW2 = FLOW + "sensor2 -> cmd\n"
BODY = """
authority 100

func act() {
    cmd = sensor
}

sensor -> act()
"""
BODY2 = (
    BODY
    + """
func act2() {
    cmd = sensor2
}

sensor2 -> act2()
"""
)


def world_1(name, queue):
    w = World(name)
    w.driver("b")
    w.driver("a", queue)
    cmd = w.chan("cmd")
    w.write_task(w.racks["b"], w.device(w.racks["b"]), cmd)
    return w, w.arc(w.racks["a"], TICK)


def world_3(name, where, two, body=False):
    w = World(name)
    w.driver("a")
    w.driver("b")
    cmd, s1 = w.chan("cmd"), w.chan("sensor")
    da, db = w.device(w.racks["a"]), w.device(w.racks["b"])
    w.write_task(w.racks["a"], da, cmd)
    w.read_task(db, s1, 0)
    if two:
        w.read_task(da, w.chan("sensor2"), 1)
    rack = w.racks["a"] if where == "driver" else w.c.racks.retrieve_embedded_rack().key
    return w, w.arc(
        rack, (BODY2 if body else FLOW2) if two else (BODY if body else FLOW)
    )


def cases():
    out = {}
    for q in ("ok", "none", "full"):
        out[f"1-{q}"] = (
            lambda q=q: world_1(f"1-{q}", q),
            "a",
            [
                (
                    "cut 0.7 click",
                    {"cut": "sever", "join": "restore", "length": 0.7, "click_at": 0.5},
                ),
                (
                    "cut 30 click",
                    {
                        "cut": "sever",
                        "join": "restore",
                        "length": 30,
                        "click_at": 20,
                        "settle": 12,
                    },
                ),
                (
                    "cut 30 quiet",
                    {
                        "cut": "sever",
                        "join": "restore",
                        "length": 30,
                        "click_at": None,
                        "settle": 12,
                    },
                ),
            ],
        )
    out["2"] = (
        lambda: world_1("2", "ok"),
        "a",
        [
            (
                "hang 6.2 let go",
                {"cut": "stall", "join": "resume", "length": 6.2, "click_at": 4.9},
            ),
            (
                "hang 6.2 keep",
                {
                    "cut": "stall",
                    "join": "resume",
                    "length": 6.2,
                    "click_at": 4.9,
                    "keep": True,
                },
            ),
            (
                "hang 6.2 no click",
                {"cut": "stall", "join": "resume", "length": 6.2, "click_at": None},
            ),
            (
                "hang 12 let go",
                {"cut": "stall", "join": "resume", "length": 12, "click_at": 8},
            ),
            (
                "hang 12 keep",
                {
                    "cut": "stall",
                    "join": "resume",
                    "length": 12,
                    "click_at": 8,
                    "keep": True,
                },
            ),
            (
                "hang 12 no click",
                {"cut": "stall", "join": "resume", "length": 12, "click_at": None},
            ),
            (
                "hang 35 let go",
                {
                    "cut": "stall",
                    "join": "resume",
                    "length": 35,
                    "click_at": 25,
                    "settle": 12,
                },
            ),
        ],
    )
    three = [
        (
            "stall 10 no click",
            {"cut": "stall", "join": "resume", "length": 10, "click_at": None},
        ),
        (
            "stall 10 let go",
            {"cut": "stall", "join": "resume", "length": 10, "click_at": 7},
        ),
        (
            "stall 10 keep",
            {
                "cut": "stall",
                "join": "resume",
                "length": 10,
                "click_at": 7,
                "keep": True,
            },
        ),
    ]
    out["3-driver"] = (lambda: world_3("3-driver", "driver", False), "b", three)
    out["3-core1"] = (lambda: world_3("3-core1", "core", False), "b", three)
    out["3-core2"] = (lambda: world_3("3-core2", "core", True), "b", three)
    out["3-driver-body"] = (
        lambda: world_3("3-driver-body", "driver", False, True),
        "b",
        three,
    )
    out["3-core1-body"] = (
        lambda: world_3("3-core1-body", "core", False, True),
        "b",
        three,
    )
    out["3-core2-body"] = (
        lambda: world_3("3-core2-body", "core", True, True),
        "b",
        three,
    )
    return out


def main():
    p = argparse.ArgumentParser()
    p.add_argument("case", choices=list(cases()))
    p.add_argument("--core-binary", type=Path, required=True)
    p.add_argument("--driver-binary", type=Path, required=True)
    p.add_argument("--out", type=Path, default=Path("late_commands"))
    p.add_argument("--tries", type=int, default=3)
    p.add_argument("--only", default="", help="runs only the faults with this text")
    a = p.parse_args(namespace=ARGS)
    make, cut, tries = cases()[a.case]
    w, task = None, None
    try:
        w, task = make()
        sensors = {"3": ("sensor",)}.get(a.case[0], ())
        if a.case.startswith("3-core2"):
            sensors = ("sensor", "sensor2")
        time.sleep(3)
        for label, cfg in tries:
            if a.only not in label:
                continue
            for i in range(a.tries):
                r = one(w, proxy=w.proxies[cut], sensors=sensors, task=task, **cfg)
                line = json.dumps(dict(case=a.case, run=label, n=i + 1, **r))
                print(line, flush=True)
                with open(ARGS.out / "results.jsonl", "a") as f:
                    f.write(line + "\n")
    except Exception:
        traceback.print_exc()
    finally:
        if w is not None:
            w.close()


if __name__ == "__main__":
    main()
