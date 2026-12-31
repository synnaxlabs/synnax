# 149 TypeScript controller

- **Author**: Patrick Dotson
- **Date**: 2026-12-31
- **Related**: [RFC 0113 - Driver - Core outages](0113-driver-core-outages.md)

This is a proposal. §7 lists the choices that need a person.

## 0 Summary

The TypeScript client gets `client.control.acquire`, which returns a `Controller` for a
sequence, with the capabilities and names of Python. Three behaviors are safer than in
Python: a refused command fails, a wait that times out throws, and a wait ends when
another writer takes a channel that the sequence commanded.

## 1 Motivation

Python writes sequences with a `Controller` (`client/py/synnax/control/controller.py`).
TypeScript can only read who controls a channel, so its users join a writer, a streamer,
and timers by hand. The Python sequences in the examples, the integration tests, and the
docs also show what is easy to get wrong:

- **A refused command is silent**: When another writer controls a channel, the Core
  drops the value, and the script goes on as if the valve moved.
- **A missed time limit is easy to ignore**: `wait_until` returns `False`, and a caller
  that does not read it goes on as if the condition was met.
- **A missing value has two causes**: A channel that is not in `read` and one with no
  value yet raise the same `KeyError`, so a wait on two sensors can fail at its start.
- **Cleanup is easy to forget**: `examples/control/press` has no `finally`, so an error
  while the tank fills leaves the press valve open.

## 2 Principles

The design relies on principles 4, 8, 9, and 12 of `docs/agents`, and adds two:

1. **A sequence never continues on a false belief**: A command with no effect, or a
   condition that was not met, is an error unless the caller asks for less.
2. **The client is not a safety system**: It stops with the process, the computer, or
   the network. The docs send the user to an Arc for protection that must outlive it.

## 3 Proposed API

### 3.0 A full sequence

This is the sequence of `control/python/write-sequences`, in both languages.

```python
with client.control.acquire(
    name="Press and vent", read=["press_pt"], write_authorities=200,
    write=["press_vlv_cmd", "vent_vlv_cmd"],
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
for (const s of ["SIGINT", "SIGTERM"]) process.once(s, () => stop.abort());

await using ctrl = await client.control.acquire({
  name: "Press and vent",
  write: ["press_vlv_cmd", "vent_vlv_cmd"],
  read: ["press_pt"],
  writeAuthorities: 200,
  signal: stop.signal,
});
try {
  await ctrl.set({ press_vlv_cmd: true, vent_vlv_cmd: false });
  const timeout = TimeSpan.seconds(30);
  await ctrl.waitUntil((c) => c.get("press_pt") > 300, { timeout });
  await ctrl.set("press_vlv_cmd", false);
  const duration = TimeSpan.seconds(10);
  const held = await ctrl.remainsTrueFor((c) => c.get("press_pt") > 280, { duration });
  console.log(held ? "Pressure held" : "Pressure dropped");
  await ctrl.set("vent_vlv_cmd", true);
  await ctrl.waitWhile((c) => c.get("press_pt") > 5);
} catch (e) {
  console.error("Sequence stopped:", e); // An error in finally would replace it.
  throw e;
} finally {
  await ctrl.set({ press_vlv_cmd: false, vent_vlv_cmd: true });
}
```

When the pressure does not reach 300, Python skips the hold check and vents. TypeScript
goes to `finally`, which also vents, unless the caller catches `WaitTimeoutError`.

### 3.1 The controller

| Python                     | TypeScript                                                        |
| -------------------------- | ----------------------------------------------------------------- |
| `acquire(...)`             | `acquire({ name, write, read, writeAuthorities, signal })`        |
| `set`, `ctrl[x] = v`       | `set(channel, value)`, `set({ ... })`                             |
| `ctrl[x]`, `get`           | `get(channel)`, `get(channel, fallback)`                          |
| `state`                    | `state`, a copy as a `Map` of channel key to value                |
| `wait_until`, `wait_while` | `waitUntil`, `waitWhile`, both `(condition, { timeout, signal })` |
| `wait_until_defined`       | `waitUntilDefined(channels, { timeout, signal })`                 |
| `remains_true_for`         | `remainsTrueFor(condition, { duration, percentage, signal })`     |
| `sleep`                    | `sleep(duration, { signal })`                                     |
| `set_authority`            | `setAuthority`, with the arguments of `Writer.setAuthority`       |
| `release`, `with`          | `release()`, `await using`                                        |
| loop inside condition      | `updates({ signal })`, an async iterable (§3.4)                   |

`Controller` is a class over one `Writer` and one `Streamer`, with no Core change. Two
Python forms have no match: `ctrl.name = v`, because JavaScript cannot await an
assignment, and `schedule`, which is only `sleep` and `set`.

- **`timeout`**: With none, a wait has no limit. Zero checks the held values once and
  then rejects. It never means "no limit", unlike `streamOpenTimeout` of the client.
- **`percentage`**: The fraction of samples, not of time, on which the condition must
  hold, from 0 to 1. The default, 1, ends the hold at the first false sample. Any other
  value, such as `90`, is an error.

### 3.2 Conditions and values

A condition is a plain function from the controller to a boolean. A wait runs it once on
the values held now, then after each frame. `remainsTrueFor` counts only the frames that
arrive after the call. Both match Python.

- **Names are checked by the compiler**: `c.get("pres_pt")` and a `set` of a `read`
  channel do not compile. For names known only at run time, `get` throws a
  `ValidationError` when the channel is not in `read`.
- **A value is a `number`**: Series return `bigint` for 64-bit integers, and `1n === 1`
  is false, so `c.get("done") === 1` would wait forever. `get` converts to `number`,
  which rounds past 2^53. `acquire` refuses a `read` channel that holds no numbers.
- **No value yet means not met**: `get` throws `NoValueError`, and a wait treats it as
  "not yet" on each check, so sensors can arrive in any order. A `timeout` still ends
  the wait. In `remainsTrueFor` it counts as a false sample, because nothing shows that
  the condition held. Any other error of the condition rejects.
- **The result must be a boolean**: The promise of an async condition is truthy, and
  would pass at once. It does not compile, and the controller refuses it at run time.
- **Only the newest sample of a frame counts**, as in Python. A dip between two samples
  of one frame is not seen.

### 3.3 Commands

`set` sends one frame, commits, and resolves when the Core answers. It rejects with
`UnauthorizedError` when the Core refused a channel, which `Writer.commitResult` reports
today. The report covers every write since the last commit, so the controller runs one
`set` at a time, in call order.

The Core refuses each channel alone: in a `set` of two valves, the one that the sequence
controls still moves. The commit does not name the refused channel, so the error names
the holders in the control state. A resolved `set` means that the Core took the command,
not that hardware moved. For that, wait on the state channel.

### 3.4 Control loops

`updates` gives the controller after each change, so a loop can await its commands:

```ts
await ctrl.waitUntilDefined("fuel_pt", { timeout: TimeSpan.seconds(5) });
for await (const c of ctrl.updates()) {
  const pressure = c.get("fuel_pt");
  if (pressure < 15) break;
  if (pressure > upper) await ctrl.set("tpc_cmd", false);
  else if (pressure < lower) await ctrl.set("tpc_cmd", true);
}
```

It skips to the newest values when the body is slow, because a queue would make the loop
act on old pressure. It starts at the next frame, whichever channels that holds, so a
channel that sends only on an event does not block it. For a channel with no value,
`get` throws `NoValueError` to the body, and `get(channel, fallback)` does not.

## 4 Behavior and failure cases

### 4.0 How a wait ends

| Event                                           | A wait, `sleep`, or `updates`          |
| ----------------------------------------------- | -------------------------------------- |
| The condition is met                            | Resolves                               |
| `timeout` passes                                | Rejects with `WaitTimeoutError`        |
| `signal` aborts                                 | Rejects with the reason of the signal  |
| Another writer took a channel it commanded      | Rejects with `UnauthorizedError`       |
| The connection drops, or the Core ends a stream | Rejects with the error of the stream   |
| `release` runs                                  | Rejects with `ControllerReleasedError` |

`remainsTrueFor` returns `false` when the condition breaks, and when no frame came. It
rejects for the other events above.

### 4.1 Lost control

The controller streams `sy_control` with the `read` channels, and compares each transfer
with `Writer.subjectKey`. It records a loss for each channel on which a `set` was
accepted. While a record stands, a pending wait rejects, and so does each new wait,
`sleep`, and `updates`, so a loss between two calls is not missed.

- **What clears a record**: An accepted `set` of the channel that started after the
  loss. Control that comes back is not enough, because the other writer can have moved
  the valve.
- **Handoff**: A `setAuthority` call that lowers the authority of a channel gives it up
  on purpose, so its loss does not count until the next `set`. Raising it is no handoff.
- **The abort pattern needs no setting**: The abort sequence of `examples/control/abort`
  waits at a low authority and commands nothing, so another writer does not end it.

A sequence that shares valves with an operator passes `lostControl: "continue"`. Then a
refused `set` resolves and a wait goes on, as in Python.

### 4.2 A sequence that stops halfway

Releasing control does not move hardware. The last command stays until another writer
sends one.

| Cause                                          | `finally` runs   | The Core frees the channels | Outputs             |
| ---------------------------------------------- | ---------------- | --------------------------- | ------------------- |
| An error, a time limit, an abort               | Yes              | On `release`                | Safe, if written so |
| Another writer took a channel                  | Yes              | It has a new holder         | That writer decides |
| Ctrl+C or SIGTERM with no listener, or a crash | **No**           | When the socket closes      | Last command stays  |
| The network drops                              | Yes, `set` fails | When the Core sees the loss | Last command stays  |

- **Ctrl+C and SIGTERM skip cleanup in Node**: Neither `finally` nor `await using` runs.
  Python runs `finally` on Ctrl+C, but not on SIGTERM, which `docker stop` and service
  managers send. Each example therefore connects both signals. The client installs no
  listener itself, because that would change how its host process ends.
- **A computer that vanishes can keep control**: The Core sets no read deadline on an
  open stream (`freighter/go/http/stream.go`). With no close from the network, it learns
  of the loss only when a send to that computer fails. Until then a writer needs a
  higher authority to take the channels, so a sequence at 255 blocks them.
- **A refused cleanup hides the first error**: An error in `finally` replaces the one
  that led there, and after lost control the final `set` is refused too. The `catch` in
  §3.0 logs the first error.
- **Cleanup runs after the abort**: `signal` ends waits, not commands, so `set` still
  works in `finally`. A wait there passes `signal: null`, as `fetch` allows.
- **A missing `await` skips a wait**: The next command then runs at once. The docs tell
  the user to turn on the lint rule `no-floating-promises`.
- **A quiet sensor looks like a steady one**: It keeps its last value, so a wait on it
  goes on. A hold with no frame returns `false`, but frames of another channel count.

### 4.3 Lost connection

The controller does not reconnect, because it would take the valves again after an
unknown time, in an unknown state. A stalled connection fails after the keep-alive limit
of the stream, 15 s by default (`streamKeepAlive` of the client).

The sequence can acquire again, and decide with fresh values. After a stall, the Core
can still hold the channels for its old writer (§4.2), and an equal authority does not
take them (`writer/controller/controller.go`). The first `set` then rejects. The script
tries again until the Core frees the channels, or acquires with a higher authority. At
255 it can only wait.

## 5 Prototype

A throwaway script sent a signal to a waiting process, on Node 26 and Python 3. Cleanup
is `finally`, and also `await using` in Node:

| Process                    | Cleanup on SIGINT | Cleanup on SIGTERM |
| -------------------------- | ----------------- | ------------------ |
| Node, no listener          | Skipped           | Skipped            |
| Node, listener that aborts | Ran               | Ran                |
| Python                     | Ran               | Skipped            |

**Not tested yet, because no Core was available**: the refusal report of `set` and its
cost, the time from lost control to the end of a wait, and the time until the Core frees
the channels of a dead process. The first follows from `writer/session.go` in the Core.

## 6 Alternatives

- **Return `false` on a time limit, as Python does**: A result that nobody reads moves
  hardware. Playwright rejects with a `TimeoutError`, as a TypeScript user expects.
- **Do not wait for the Core in `set`**: Faster by one round trip, and it hides a
  refused command. §5 gives the cost.
- **Only watch `sy_control`, with no commit in `set`**: The transfer can arrive after
  the command, so a refused command can look accepted.
- **A condition as data**, such as `{ press_pt: { gt: 300 } }`: A function covers every
  case with syntax that the user knows. The data form can be added later.
- **RxJS, or a run engine that takes steps, as in Bluesky**: Plain steps in order read
  best. RxJS adds a dependency to a public type, and an engine owns the control flow,
  which principle 3 advises against.

## 7 Open questions

1. **Does losing control stop the sequence by default?** Recommended: yes, with
   `lostControl: "continue"` to opt out. A stopped sequence is visible, and one that
   goes on without its valves is not. The default then differs from Python.
2. **Does a time limit throw?** Recommended: yes. This also differs from Python.
3. **Does Python get the same two behaviors?** Recommended: yes, as an opt-in argument
   of `acquire`, in a separate issue. A new default breaks existing sequences.
4. **Does a wait fail on a stale sensor?** Recommended: not at first. A later `maxAge`
   on `read` channels adds it with no break.
5. **Does `acquire` take a safe state that `release` writes?** Recommended: no. Cleanup
   often needs an order and a wait, and a dead process writes nothing.
6. **Is `get` always a `number`?** Recommended: yes. Only a value past 2^53 rounds, and
   a `bigint` that never equals `1` is a silent hang.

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
