# Theme: test quality

Make weak tests prove what they claim. Read `docs/agents/testing.md` and the toolchain
guide of each language you touch first.

1. List the test lines added on `main` in the last 14 days, one commit `$sha` at a time:

   ```sh
   git log --since=14.days --no-merges --format='%h %s' main
   git show -U0 --format= "$sha" -- '*_test.go' '*.spec.ts' '*.spec.tsx' \
     '*_test.cpp' '*/test_*.py' | grep '^[+@]'
   ```

2. Each added line that matches a pattern below is a candidate. Open the test, read it
   with the code it tests, and decide. Aim for 30, then go on until your time ends.

Look for:

- **Weak assertions**: a test that checks only that a value exists, is not nil, or did
  not throw (`ToNot(BeNil())`, `toBeDefined()`, `not.toThrow()`), when it can check the
  value itself. A test with no assertion. An error check with no check of the result.
- **Mocks where a real thing works**: `vi.mock` of a Synnax module, a hand-written fake
  of a Synnax interface, or a patched internal. `AGENTS.md` wants the real thing with
  test config (an in-memory DB, a fake cluster). Mock only at the external boundary.
- **Tests of style, not behavior**: assertions on CSS class names.
- **Shape faults**: a `Describe` with a single child, a test that depends on another
  test, and random data.

Change only tests. When a stronger assertion fails, the test found a bug: revert your
change to that test, and put the bug in the report. Run each changed test five times
before you push. Batch the fixes of one package in one PR ("Batches" above).
