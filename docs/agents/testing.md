# Testing guide

Per-language frameworks, rules, and examples live in the toolchain docs
(`docs/agents/toolchains/*.md`): Vitest (TS), Ginkgo/Gomega (Go), pytest (Python),
Google Test + testutil (C++). All BDD-style; tests co-located with source (TS/Go/C++) or
in `tests/` (Python).

## Universal practices

- Descriptive "should"-style names; AAA (arrange, act, assert); one behavior per test.
- Fast (unit tests <100ms), deterministic (no flaky tests, no random data), independent
  (no inter-test dependencies).
- Mock via interfaces / dependency injection, not by patching internals.

## Live-Core tests

Client (TS/Python/C++) tests, Pluto and Console live-Core specs, and Driver tests
connect to a Core (login `synnax`/`synnax-test-password`). They read `SYNNAX_TEST_HOST`
and `SYNNAX_TEST_PORT`, and default to `localhost:9090`. TS specs never read them: the
Vitest config reads them with `testCore()` from `@synnaxlabs/vite-plugin` and provides
the address to every project as `synnaxTestCore`, as `console/vite.config.ts` does.

Parallel sessions share this machine. Build a Core from your worktree and run it on a
free port. Never use, stop, or replace a Core that you did not start.

```bash
cd core && go build -o synnax . && cd ..
lsof -nP -iTCP:9190 -sTCP:LISTEN # no output means the port is free
./core/synnax start -mi -l localhost:9190 --password synnax-test-password
```

Start it in the background; in-memory state is lost on restart. Then set
`SYNNAX_TEST_PORT` on every test run, because a directory target can include live-Core
specs:

```bash
SYNNAX_TEST_PORT=9190 pnpm test:console
cd client/py && SYNNAX_TEST_PORT=9190 uv run pytest tests/test_channel.py
SYNNAX_TEST_PORT=9190 bazel test //client/cpp/channel:all
```

- `SYNNAX_TEST_PORT` does not move a Core. A Core reads `-l` (`--listen`) or
  `SYNNAX_LISTEN`.
- `SYNNAX_TEST_DRIVER=true` makes the Console's sample project spec fail unless the
  Core's embedded Driver runs its Arc programs. The integration workflow sets it.
- A Core needs a license to answer API calls. It reads `SYNNAX_LICENSE_KEY`. Look for
  `license active` in its log.
- A Core older than your branch fails specs in ways that look like regressions. Rebuild
  it after a merge.
- `uv run tc` does not read `SYNNAX_TEST_PORT`. Give it the Core's port with `--port`,
  and the root password with `--password synnax-test-password`.
- A Pluto spec that changes a built-in record, such as a series color, goes in a
  `*.builtins.spec.ts` or `*.builtins.spec.tsx` file. The `builtins` project runs these
  files one at a time, after every other spec, because every spec file shares the
  built-ins of one Core.

### Dev Console on a free port

```bash
SYNNAX_CONSOLE_PORT=5190 pnpm dev:console-vite
```

`SYNNAX_CONSOLE_PORT` names the Vite port (default 5173). Vite exits if its port is
taken. The dev Console starts on the Cores list like the desktop build: add the Core
there. To pin it to one Core, as the browser build is, set the
`synnax-dev-connection-port` local storage key to that Core's port.

`pnpm dev:console` stays on 5173, and its single-instance plugin blocks a second one.
Use `pnpm dev:console-vite` for parallel work.

## Console speed

Measure what an action in the Console costs on your branch and on `main`, on a Core that
you started:

```bash
SYNNAX_TEST_PORT=9190 pnpm --filter @synnaxlabs/console bench --base main
```

It builds both versions, opens each in its own page, and takes turns between them. For
each action it prints the median and the range of the CPU time, and the load of the
machine. It advises and gates nothing.

- The time is of the page's main thread in Chromium, and of the page's whole process in
  WebKit. Do not compare the two engines. WebKit needs macOS.
- `--engine webkit` takes one engine, and `--rounds 20` narrows a wide range.
- `--base-dir` and `--head-dir` name builds you already have.
- `--scenario modals` measures the largest connect forms instead of the largest property
  forms. To measure another screen, add a `Scenario` beside `console/bench/forms.ts`.

## Integration testing (`/integration/`)

A custom Python **test conductor** orchestrates the full stack: Go server +
TS/Python/C++ clients. Console UI tests use Playwright.

### Build & run sequence

Integration tests need a running Synnax server with the embedded Console:

```bash
pnpm build:console-vite                                   # 1. build Console web assets
cp -R console/dist/* core/pkg/console/dist/               # 2. copy into Core's embed dir
cd core && go build -ldflags="-w -s" -o synnax . && cd .. # 3.
mkdir -p ~/synnax-data && cd ~/synnax-data                # 4. start server (in-memory)
./path/to/synnax start -mi --password synnax-test-password &
cd integration && uv run tc console --password synnax-test-password # 5. run tests
```

The Core always embeds `core/pkg/console/dist`. It serves the Console when that
directory holds an `index.html`, and a fallback page otherwise.

### Test conductor CLI (`uv run tc`)

- `tc console` — all cases in `console_tests.json` (1-part: file)
- `tc console/label` — cases matching "label" (2-part: file + case filter)
- `tc console/channel/calc` — file + sequence + case filter (3-part)
- `tc -f modbus` — global filter across all test files
- Options: `--headed` (Playwright headed mode), `--slow-mo <ms>` (delay per Playwright
  action), `-d <rack>` (driver rack name), `--logs` (stream case logs as they happen
  instead of only after a failure), `--port <port>` (the Core to test, default 9090)
- `--browsers <n>` limits how many Console tests run at once.
- `--cores <n> --core-binary <path>` runs sequences on n Cores at once. The conductor
  starts the extra Cores on the ports after `--port` and stops them at exit. A test that
  holds NI runs on the first Core, and an `isolated` sequence runs alone at the end.
- `--shard <k>/<n>` runs part k of n of the selected tests. Shards split whole sequences
  by the test times in `tests/durations.json`, so give each shard the same other flags.
  A sequence marked `independent` splits into single tests.
  `scripts/update_durations.py` rebuilds the file from CI test results.

### Organization

JSON sequence files in `/integration/tests/`: `console_tests.json`, `driver_tests.json`,
`arc_tests.json`, `control_tests.json`, and others. Each defines sequences of cases
running sequentially or async with configurable pool sizes. A case runs for at most its
`timeout` seconds (default 300), then the conductor marks it TIMEOUT and moves on.

The conductor runs each failed case one more time. A failed case of an asynchronous
sequence runs again with the whole sequence, because it can need its peers, and each
case keeps the result of its last run. Mark the sequence `independent` to run only the
failed cases again.

Console test helpers in `/integration/console/`: `layout.py` (navigation, toolbars,
keyboard), `context_menu.py`, `range/` / `tasks.py` / `statuses.py` (resource helpers),
`case.py` (base `ConsoleCase` with Playwright setup).

- Several Consoles: `ConsoleCase.open_console()` opens one more Console, with its own
  login, on the project of the test. `tests/console/collaboration/` holds the cases.
- A slow link: the `round_trip_ms` parameter of any Console case adds latency between
  each Console and the Core, from when that Console is ready. `proxied = True` puts a
  proxy on each link, in `self.proxies`, so a case can `delay`, `stall`, or `sever` one.

### Environment dependencies

- Console tests: only the Synnax server (most tests).
- Driver tests: hardware simulators (OPC UA, Modbus, ...). The Console OPC UA and Modbus
  task tests run from `driver_tests.json` to balance job time; they and task lifecycle
  need `OPCUASim` or `ModbusSim`.
- NI form tests may fail with notification overlays when no driver is connected.

### Debugging failures

Every run writes a debug bundle to `integration/tests/results/run-<ts>[-<name>]/` (also
via the `latest` symlink): `summary.json`, `server.log`, and per-test `tests/<case>/`
dirs with `trace.zip` (on failure), a sliced `server.log`, and screenshots/exports. CI
uploads the directory as a `test-results-<os>-<name>` artifact.

For triage workflow (including pulling CI bundles via `gh run download`), use the
`synnax-integration-debug` skill (`.agents/skills/synnax-integration-debug/SKILL.md`).

For writing integration tests — especially Arc reactive-runtime gotchas — see
`docs/agents/integration-test.md`.
