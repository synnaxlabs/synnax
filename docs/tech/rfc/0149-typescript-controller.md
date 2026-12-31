# 149 TypeScript controller

- **Author**: Patrick Dotson
- **Date**: 2026-12-31
- **Related**: [RFC 0113 - Driver - Core outages](0113-driver-core-outages.md)

This is a proposal. Nothing here is agreed yet: §7 lists the choices that need a person.

## 0 Summary

The TypeScript client gets `client.control.acquire`, which returns a `Controller` for a
sequence: command channels, wait for a condition, hold, and release. The capabilities
and their names match Python. Three behaviors are safer than in Python today: a refused
command fails, a wait that times out throws, and a wait ends when another writer takes a
channel that the sequence commanded.

## 1 Motivation

Python writes sequences with a `Controller` (`client/py/synnax/control/controller.py`).
TypeScript can only read who controls a channel (`client/ts/src/control/client.ts`), so
a TypeScript user joins a writer, a streamer, and timers by hand.

The Python sequences in `client/py/examples/control`, `integration/tests/client`, and
the docs need the same few steps: command some valves, wait for a sensor with a time
limit, hold, and put the valves in a safe state at the end. They also show what is easy
to get wrong:

- **A refused command is silent**: When another writer controls a channel, the Core
  drops the value and the script goes on as if the valve moved.
- **A missed time limit is easy to ignore**: `wait_until` returns `False`. A caller that
  does not read the result continues as if the condition was met.
- **A missing value has two causes**: `ctrl["x"]` raises the same `KeyError` for a
  channel that is not in `read` and for one that has no value yet. With two `read`
  channels, the first frame can hold only one of them, and the wait then fails.
- **A control loop hides in a condition**: `examples/control/tpc` commands a valve from
  inside the function that it gives to `wait_until`.
- **Cleanup is easy to forget**: `examples/control/press` has no `finally`, so an error
  while the tank fills leaves the press valve open.

## 2 Principles

The design relies on principles 4, 8, 9, and 12 of `docs/agents`, and adds two rules:

1. **A sequence never continues on a false belief**: A command that had no effect, or a
   condition that was not met, is an error unless the caller asks for less.
2. **The client is not a safety system**: It can stop with the process, the computer, or
   the network. The docs say so, and send the user to an Arc for protection that must
   outlive the script.

## 3 Proposed API

### 3.0 A full sequence

This is the sequence of `control/python/write-sequences`, in both languages.

```python
with client.control.acquire(
    name="Press and vent",
    write=["press_vlv_cmd", "vent_vlv_cmd"],
    read=["press_pt"],
    write_authorities=200,
) as ctrl:
    try:
        ctrl.set({"press_vlv_cmd": True, "vent_vlv_cmd": False})
        reached = ctrl.wait_until(lambda c: c["press_pt"] > 300, timeout=30)
        ctrl["press_vlv_cmd"] = False
        if reached:
            held = ctrl.remains_true_for(lambda c: c["press_pt"] > 280, duration=10)
            print("Pressure held" if held else "Pressure dropped")
        ctrl["vent_vlv_cmd"] = True
        ctrl.wait_while(lambda c: c["press_pt"] > 5)
    finally:
        ctrl.set({"press_vlv_cmd": False, "vent_vlv_cmd": True})
```

```ts
const stop = new AbortController();
process.once("SIGINT", () => stop.abort());

await using ctrl = await client.control.acquire({
  name: "Press and vent",
  write: ["press_vlv_cmd", "vent_vlv_cmd"],
  read: ["press_pt"],
  writeAuthorities: 200,
  signal: stop.signal,
});
try {
  await ctrl.set({ press_vlv_cmd: true, vent_vlv_cmd: false });
  await ctrl.waitUntil((c) => c.get("press_pt") > 300, {
    timeout: TimeSpan.seconds(30),
  });
  await ctrl.set("press_vlv_cmd", false);
  const held = await ctrl.remainsTrueFor((c) => c.get("press_pt") > 280, {
    duration: TimeSpan.seconds(10),
  });
  console.log(held ? "Pressure held" : "Pressure dropped");
  await ctrl.set("vent_vlv_cmd", true);
  await ctrl.waitWhile((c) => c.get("press_pt") > 5);
} finally {
  await ctrl.set({ press_vlv_cmd: false, vent_vlv_cmd: true });
}
```

The two differ in one path. When the pressure does not reach 300, Python skips the hold
check and vents, and TypeScript goes to `finally`, which also vents. A caller that wants
to go on catches `WaitTimeoutError`.

### 3.1 The controller

| Python                | TypeScript                                                        |
| --------------------- | ----------------------------------------------------------------- |
| `acquire(...)`        | `acquire({ name, write, read, writeAuthorities, signal })`        |
| `set`, `ctrl[x] = v`  | `set(channel, value)`, `set({ ... })`                             |
| `ctrl[x]`, `get`      | `get(channel)`, `get(channel, fallback)`                          |
| `state`               | `state`, a copy as a `Map` of channel key to value                |
| `wait_until`          | `waitUntil(condition, { timeout, signal })`                       |
| `wait_while`          | `waitWhile(condition, { timeout, signal })`                       |
| `wait_until_defined`  | `waitUntilDefined(channels, { timeout, signal })`                 |
| `remains_true_for`    | `remainsTrueFor(condition, { duration, percentage, signal })`     |
| `sleep`               | `sleep(duration, { signal })`                                     |
| `set_authority`       | `setAuthority`, with the arguments of `Writer.setAuthority`       |
| `release`, `with`     | `release()`, `await using`                                        |
| loop inside condition | `updates({ signal })`, an async iterable (§3.4)                   |
| `ctrl.name = v`       | None. JavaScript cannot await an assignment, so an error is lost. |
| `schedule`            | None. It is `sleep` and `set`.                                    |

`Controller` is a class over one `Writer` and one `Streamer`. It adds no route and no
Core change.

### 3.2 Conditions and values

A condition is a plain function from the controller to a boolean. It runs once on the
values held now, then after each frame, as in Python.

- **Names are checked by the compiler**: `acquire` infers the names in `read` and
  `write`, so `c.get("pres_pt")` and a `set` of a `read` channel do not compile. Names
  that are only known at run time have the type `string`, and `get` throws a
  `ValidationError` for a channel that is not in `read`.
- **A value is a `number`**: Series return `bigint` for 64-bit integers, and `1n === 1`
  is false, so `c.get("done") === 1` would wait forever on an `int64` channel. `get`
  converts to `number`, which rounds an integer past 2^53. `acquire` refuses a `read`
  channel that holds no numbers, such as a string channel. Python accepts one, and it
  then never gets a value.
- **No value yet means not met**: `get` throws `NoValueError`, and a wait treats it as
  "not yet" on each check, so sensors can arrive in any order. A `timeout` still ends
  the wait. Any other error of the condition rejects the wait.
- **The result must be a boolean**: An async condition returns a promise, which is
  truthy, and would pass at once. It does not compile, and the controller refuses any
  result that is not a boolean, for a caller without types.
- **Only the newest sample of a frame counts**: This matches Python. A dip between two
  samples of one frame is not seen.

### 3.3 Commands

`set` sends one frame, commits, and resolves when the Core answers. It rejects with
`UnauthorizedError` when the Core refused a channel. `Writer.commitResult` reports
exactly this today. The report covers every write since the last commit, so the
controller runs one `set` at a time, in call order.

The Core refuses each channel alone: in a `set` of two valves, the one that the sequence
controls still moves. The commit does not say which channel was refused, so the
controller reads the control state and names the holders that it finds.

A resolved `set` means that the Core took the command, not that hardware moved. For
that, wait on the state channel.

### 3.4 Control loops

`updates` gives the controller after each change, so a loop can await its commands:

```ts
for await (const c of ctrl.updates()) {
  const pressure = c.get("fuel_pt");
  if (pressure < 15) break;
  if (pressure > upper) await ctrl.set("tpc_cmd", false);
  else if (pressure < lower) await ctrl.set("tpc_cmd", true);
}
```

It skips to the newest values when the body is slow, and never queues. A queue would
make the loop act on old pressure. It starts once each `read` channel has a value.

## 4 Behavior and failure cases

### 4.0 How a wait ends

| Event                                           | A pending wait, `sleep`, or `updates`  |
| ----------------------------------------------- | -------------------------------------- |
| The condition is met                            | Resolves                               |
| `timeout` passes                                | Rejects with `WaitTimeoutError`        |
| `signal` aborts                                 | Rejects with the reason of the signal  |
| Another writer takes a channel it commanded     | Rejects with `UnauthorizedError`       |
| The connection drops, or the Core ends a stream | Rejects with the error of the stream   |
| `release` runs                                  | Rejects with `ControllerReleasedError` |

`remainsTrueFor` answers a question, so it returns `false` when the condition breaks,
and when no sample came. It rejects for the other events above.

### 4.1 Lost control

The controller streams `sy_control` with the `read` channels, and compares each transfer
with `Writer.subjectKey`. A loss ends the waits only for a channel that the sequence
commanded. This rule needs no setting for the common abort pattern: the abort sequence
of `examples/control/abort` waits at a low authority, commands nothing, and so does not
fail when the nominal sequence takes the valves. A `setAuthority` call on a channel is a
handoff, so its loss does not count until the next `set`.

A sequence that shares valves with an operator on purpose passes
`lostControl: "continue"`. Then a refused `set` resolves and a wait goes on, as in
Python.

### 4.2 A sequence that stops halfway

Releasing control does not move hardware, in any language. The last command stays until
another writer sends one.

| Cause                              | `finally` runs   | The Core frees the channels | Outputs             |
| ---------------------------------- | ---------------- | --------------------------- | ------------------- |
| An error, a time limit, an abort   | Yes              | On `release`                | Safe, if written so |
| Another writer took a channel      | Yes              | It has a new holder         | That writer decides |
| Ctrl+C or SIGTERM with no listener | **No**           | When the socket closes      | Last command stays  |
| The process dies                   | No               | When the socket closes      | Last command stays  |
| The network drops                  | Yes, `set` fails | When the Core sees the loss | Last command stays  |

Six cases need care:

- **Ctrl+C skips `finally` in Node**: Python raises `KeyboardInterrupt`, so `finally`
  runs. Node ends the process, and runs neither `finally` nor `await using`. Each
  example therefore connects `SIGINT` to `signal`. The client does not install a
  listener itself, because a library that changes how a process ends surprises its host.
- **A computer that vanishes can keep control**: The Core sets no read deadline on an
  open stream (`freighter/go/http/stream.go`). With no close from the network, it learns
  of the loss only when a send to that computer fails. Until then a writer needs a
  higher authority to take the channels, so a sequence at 255 blocks them.
- **A refused cleanup hides the first error**: In JavaScript, an error in `finally`
  replaces the one that led there. After lost control, the final `set` is refused too.
  The docs show a `catch` that logs the first error.
- **Cleanup runs after the abort**: `signal` ends waits, not commands, so `set` still
  works in `finally`. A wait in `finally` passes `signal: null`, as `fetch` allows, or
  it rejects at once.
- **A missing `await` skips a wait**: `ctrl.waitUntil(...)` with no `await` lets the
  next command run at once. The docs tell the user to turn on the lint rule
  `no-floating-promises`. The compiler cannot catch this.
- **A quiet sensor looks like a steady one**: A sensor that stops keeps its last value,
  so `press_pt > 280` stays true. This matches Python (§7, question 4).

### 4.3 Lost connection

The controller does not reconnect. A lost connection releases control, so a reconnect
would take the valves again after an unknown time, in an unknown state. The sequence can
acquire again, and decide with fresh values. A stalled connection fails after the stream
keep-alive limit, 15 s by default, which `streamKeepAlive` of the client changes.

## 5 Prototype

A throwaway script tested the claim that decides how a sequence stops. It sent `SIGINT`
to a waiting process on Node 26 and on Python 3:

| Process                          | `finally` | Disposal of `await using` |
| -------------------------------- | --------- | ------------------------- |
| Node, no listener                | Skipped   | Skipped                   |
| Node, `SIGINT` aborts the signal | Ran       | Ran                       |
| Python                           | Ran       | Not applicable            |

**Not tested yet, because no Core was available**: the refusal report of `set` and its
cost, the time from lost control to the end of a wait, and the time until the Core frees
the channels of a dead process. The Core source supports each one
(`core/pkg/distribution/framer/writer/session.go` and `free.go`).

## 6 Alternatives

- **Return `false` on a time limit, as Python does**: One meaning in both languages. A
  result that nobody reads then moves hardware. Playwright and `fetch` both reject on a
  time limit, so a TypeScript user expects an error.
- **Do not wait for the Core in `set`**: Faster by one round trip, and it hides a
  refused command. §5 gives the cost.
- **Only watch `sy_control`, with no commit in `set`**: The transfer can arrive after
  the command, so a refused command can look accepted.
- **A condition as data**, such as `{ press_pt: { gt: 300 } }`: The Core could evaluate
  it. A function covers every case with syntax that the user knows. The data form can be
  added later as a second accepted type.
- **RxJS observables**: Strong for joining streams, but a sequence reads best as steps
  in order. An observable also adds a dependency to a public type.
- **A run engine that takes a list of steps**, as in Bluesky: It can pause, resume, and
  run cleanup on an abort. It owns the control flow, which principle 3 advises against.
  An Arc is the Synnax answer for a sequence that must outlive its script.
- **Reconnect with the hardened streamer**: See §4.3.

## 7 Open questions

Most important first.

1. **Does losing control stop the sequence by default?** Recommended: yes, with
   `lostControl: "continue"` to opt out. A stopped sequence is visible. One that goes on
   without its valves is not. The cost is a different default from Python.
2. **Does a time limit throw?** Recommended: yes. The cost is a second difference from
   Python.
3. **Does Python get the same two behaviors?** Recommended: yes, as an opt-in argument
   of `acquire` first, because a new default breaks existing sequences. This is a
   separate issue.
4. **Does a wait fail on a stale sensor?** Recommended: not in the first version. A
   later `maxAge` on `read` channels adds it with no break.
5. **Does `acquire` take a safe state that `release` writes?** Recommended: no. Cleanup
   often needs an order and a wait, which `finally` shows clearly. A `safeState` can
   also suggest protection that a dead process does not give. It can be added later.
6. **Is `get` always a `number`?** Recommended: yes. A 64-bit counter past 2^53 is rare
   in a condition, and a `bigint` that never equals `1` is a silent hang.

## 8 Implementation phases

| Phase | Scope                                            | Touches                                | Depends on |
| ----- | ------------------------------------------------ | -------------------------------------- | ---------- |
| 1     | Acquire, command, and release from TypeScript    | `client/ts/src/control`                | -          |
| 2     | Wait for conditions in the TypeScript controller | `client/ts/src/control`                | 1          |
| 3     | End waits when the controller loses control      | `client/ts/src/control`                | 2          |
| 4     | Add hold checks and control loops to TypeScript  | `client/ts/src/control`                | 2          |
| 5     | Add TypeScript example sequences                 | `client/ts/examples/node`              | 3, 4       |
| 6     | Show TypeScript on the sequence pages            | `site/docs/src/docs/reference/control` | 3, 4       |

Phases 1 to 4 change the client interface, so they are `review/human`. Phases 5 and 6
are `review/bot`. Each is about 200 lines with its specs, which run against a live Core.
