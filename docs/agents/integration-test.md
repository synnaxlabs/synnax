# Writing integration tests

How to write integration tests well, focused on Arc, where reactive-runtime semantics
make naive tests flaky or silently wrong. For running tests and reading debug bundles,
see `docs/agents/testing.md`.

## Where tests live

- Cases are Python files under `integration/tests/<area>/`, registered in
  `integration/tests/<area>_tests.json` as `"<area>/<file_stem>"`.
- The conductor maps case name → file by stem and runs every concrete `TestCase`
  subclass that the file defines (class names need not match the file). A class whose
  name starts with `_` does not run.

## Structure conventions

Model new Arc tests on the existing ones — they are the source of truth for API and
style: `bodies_in_place.py` (`stage {}`/`sequence {}` bodies in place, nesting),
`stl_math.py` (shared-trigger pattern, `@dataclass` case lists), `stage_routing.py` /
`thermal_monitor.py` (sequence/stage transitions).

Headless Arc tests extend `ArcCase` (`tests.arc.arc`) and must define `arc_source`,
`arc_name_prefix`, `start_cmd_channel`, `subscribe_channels`. Keep broad tests readable:

- Break Arc source into labeled sections with a single-line divider:
  `// ──── value variables ────`. Short labels, no numbering (`Group A`, etc.).
- Group output channels into per-section lists concatenated into one `OUTPUTS`;
  `subscribe_channels = OUTPUTS` (only channels you assert on).
- Create channels in typed buckets via `create_virtual_channels`.
- One `_verify_*` method per section, called in order from `verify_sequence_execution`.
- `@dataclass` case list + loop when the same assertion repeats over varying inputs (as
  in `stl_math.py`).

## Triggers: Shared start by default

The base class fires `start_cmd_channel` once on program load. Point every sequence's
entry at it (`vars_start => a_main`, `=> b_main`, ...) so all sequences activate
concurrently off one trigger; each `_verify_*` drives only its own inputs. Separate
trigger channels only when a section genuinely needs independent activation (one source
would fan out into conflicting transitions, or a flow must stay gated until a later
step).

## Arc runtime semantics (the traps)

- **Stage flows run concurrently.** Every flow executes asynchronously each cycle —
  never rely on line order within a stage for a value to be ready.
- **No same-tick read-after-write.** A flow cannot observe a variable written on the
  same tick. Latch on one tick, read on a later one.
- **`=` on a channel read/write variable takes effect in line order.** When a stage
  starts, a write above the `=` line goes to the earlier channel, and a write below it
  goes to the new one.
- **Stage entry ignores pre-activation writes.** Channel values written before a stage
  is active are dropped. Emit a readiness marker on entry (`1 -> a_ready`) and
  `wait_for_eq("a_ready", 1)` before driving that stage.
- **First truthy transition wins.** When several `=>` transitions can be truthy (a
  `bool` `true`, or a non-zero numeric) in one cycle, the first in line order fires.
  Keep transitions mutually exclusive or split across stages.
- **Variable kinds.** _literal_ (`:=` / `$=`, a stateful value cell), _channel read_
  (read-only stream over channels), and _channel read/write_ (aliases a channel it reads
  and writes). A `:=` literal re-seeds to its declared value on every scope entry. A
  `$=` in a stage or sequence persists. The `$=` of a function resets each time the
  stage, sequence, or step that calls it starts. Top-level variables are immutable;
  declare mutable variables in a sequence or stage.

## No timing hacks

- No `time.now()` in the Arc program unless timing is what's being verified.
- Never `sy.sleep` / `time.sleep` — use bounded polling helpers (`wait_for_eq`,
  `wait_for_gt`, `wait_for_ge`, ...), which fail fast with a clear message. Ruff
  (`TID251`) enforces this in `tests/`. A wait the test needs, such as a hold or a fixed
  sample window, calls `framework.utils.hold(duration, reason=...)`.
- When a sample makes a stage leave, each line of the stage that takes the sample still
  runs in that cycle, before the transition acts. A test can assert what those lines
  write. Work that needs a later cycle, such as a wait, does not finish.

## Test vectoring

- Derive the case matrix from proven behavior (the feature's own unit tests), not
  assumptions about the runtime.
- Each vector gets its own input (prefer the shared start trigger) and output so a
  failure points at exactly one line.
- Cover the axes that matter: scope, variable kind, source kind, sink kind, data type.
