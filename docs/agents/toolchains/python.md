# Python development

## Packages

uv workspace (members defined in root `pyproject.toml`): `/client/py/` (Synnax client),
`/alamos/py/` (instrumentation), `/freighter/py/` (transport), `/x/py/` (shared
utilities), `/integration/` (test conductor), and the repo scripts. Internal deps
resolve via workspace sources. Build backend: hatchling.

The workspace and CI run the Python in `.python-version`. Published packages support
3.13+ (SPEC 0): Ruff `target-version` and mypy `python_version` reject newer syntax and
APIs.

## Dependency floors

The runtime floor of each dependency of `synnax`, `synnax-freighter`, `synnax-x`, and
`alamos` is the newest release that is at least 7 days old. NumPy and pandas are the
exceptions: their floors follow SPEC 0, the oldest minor release of the last 24 months.
The client docs promise users that window.

- A dependency upgrade raises each floor except NumPy and pandas, together with
  `uv.lock`.
- `.github/scripts/check_spec0_py.py` fails a floor that has no wheel for a supported
  Python and platform, and a NumPy or pandas floor above the window. It runs nightly and
  when a `pyproject.toml` floor changes.
- Do not add an upper cap to a runtime dependency.
- When a floor has no wheel for a supported Python or for Windows ARM, add a marker line
  with the first release that has one.
- Free-threaded builds are out of this rule: no marker can select them, so CI tests them
  on the locked versions only.
- Another workspace member must not set a higher floor for the same dependency, because
  that lifts the `*-lowest` CI jobs above the floors. Those jobs fail when it does.

## Commands

```bash
cd client/py
uv sync                  # install dependencies
uv add <pkg>             # add a dependency
uv run pytest            # tests
uv run ruff format .     # format
uv run ruff check --fix  # lint + import sort
uv run mypy .            # strict type check
uv build                 # build distribution
```

Always prefix with `uv run`. Client CLI: `uv run sy --help`.

## Style

- Ruff: the root `pyproject.toml` holds the base config, and each package `extend`s it
  with its own rules. 88-char lines, target py313. Rules: `F`, `I`, `B`, `DTZ`, `E501`,
  `E7`, `E9`, `PLE`, `PLR1722`, `UP`, `SIM`, `C4`, `RET`, `PIE`, `PERF`, `RUF`, `S110`,
  `S306`, `S323`, `S501` to `S507`, `ASYNC` (not in the client and Freighter
  `tests/**`), `EXE`, `FURB`, `PGH`, `PLW1508`, `T10`, `TID252`, `W605`, `YTT`, and `PT`
  (not in `integration`). The published packages also select the preview rule `PLW1514`:
  pass `encoding="utf-8"` to every text file open. `.github/scripts` selects the preview
  rule `ASYNC401`: expect an exception group with `pytest.RaisesGroup`, which checks
  what the group holds.
- mypy strict with the Pydantic plugin. Fix type issues early.
- Type hints on every function signature.
- Pydantic models for validation at API boundaries (they validate at runtime).

## Packages & naming

- A package is a directory whose `__init__.py` re-exports the public surface from its
  leaf modules (`client.py`, `payload.py`, `writer.py`) and declares it in `__all__`.
  Consumers import from the package, never the leaf module.
- Names are contextual to their module: `channel.Client`, `channel.Writer`,
  `framer.Streamer` (see the root namespace rule). The core type may share the package
  name: `channel.Channel`.
- The top-level `synnax/__init__.py` flattens the public SDK surface; name collisions
  resolve with import aliases, never by renaming the source class.
- A public function takes the `Crude*` form of a value, such as `CrudeTimeSpan`, and
  converts it inside. It returns the specific type, such as `TimeSpan`, never the crude
  form.
- Never use `TYPE_CHECKING`; `scripts/check_suppressions_py.py` fails CI on any use.
  Break an import cycle by moving the shared type into a module both sides import, or by
  importing the module instead of names from it.

## Docstrings

The universal body-comment and doc-comment rules in the root AGENTS.md apply. Python
form: Sphinx/reST field style in triple-quoted docstrings. Fields: `:param name:`,
`:returns:` (not `:return:`), `:raises Type:`. Never Google `Args:`/`Returns:` style;
`scripts/check_docstrings_py.py` fails CI on it. Never put types in docstrings;
signatures carry them.

```python
def create(self, name: str) -> Channel:
    """Creates a new channel with the given name.

    :param name: A human-readable name for the channel.
    :returns: The created channel with its key populated.
    :raises ValidationError: If name is empty or already taken.
    """
```

## Testing (pytest)

- `test_*.py` under `tests/`; class-based organization (`TestChannelCreation`) with
  docstrings; "should"-style descriptive names.
- Fixtures in `conftest.py` (session/class/function scoped) instead of setup/teardown
  methods; yield-style fixtures for teardown.
- Custom markers declared in `pyproject.toml`: `@pytest.mark.channel`, `framer`, `auth`,
  `multi_node`, etc. Run subsets with `uv run pytest -m channel`.
- `with pytest.raises(ExceptionType)` for exceptions; `@pytest.mark.parametrize` for
  table-driven tests; `@pytest.mark.asyncio` (pytest-asyncio) for async.
