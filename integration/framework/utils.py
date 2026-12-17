#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Integration test utilities — helpers specific to test execution.

Only integration-specific helpers belong here (fixture paths, results paths,
assertion helpers, etc.). General-purpose utilities (OS info, string helpers,
WebSocket handling, color conversion, etc.) belong in the ``x`` package
located at ``x/py/``.
"""

import json
import os
import re
import shutil
import tempfile
import uuid
from collections.abc import Iterator
from contextlib import contextmanager
from urllib.parse import parse_qs, urlparse

from pydantic import JsonValue, TypeAdapter

import synnax as sy
from x.telem import to_float

# Fixtures directory for test data (SVGs, JSONs, etc.)
_FIXTURES_DIR = os.path.join(os.path.dirname(__file__), "..", "tests", "fixtures")

# The Core's service directory, holding the canonical import golden files
# (e.g. lineplot/versions/testdata/import_v5.json). Referenced directly so the
# integration suite and the Core's own tests share one corpus.
_CORE_SERVICE_DIR = os.path.join(
    os.path.dirname(__file__), "..", "..", "core", "pkg", "service"
)


def get_core_fixture_path(relative: str) -> str:
    """Get the full path of a golden file in the Core's service testdata.

    :param relative: Path relative to ``core/pkg/service``, e.g.
        ``lineplot/versions/testdata/import_v5.json``.
    :returns: Full path to the golden file.
    :raises FileNotFoundError: If the golden file doesn't exist.
    """
    path = os.path.join(_CORE_SERVICE_DIR, relative)
    if not os.path.exists(path):
        raise FileNotFoundError(f"Core golden file not found: {path}")
    return path


@contextmanager
def named_envelope_copy(path: str, *, name: str) -> Iterator[str]:
    """Temp copy of ``path`` named ``{name}.json``.

    An envelope's ``name`` header wins over the filename fallback, and several
    goldens share one header name, so a name-carrying envelope gets its header
    rewritten to ``name``. A versionless state (no header) keeps the untouched
    golden bytes and takes the filename-fallback path.

    :param path: Path of the envelope to copy.
    :param name: Name the import must produce.
    :returns: A context manager yielding the temp copy's path.
    """
    with open(path, encoding="utf-8") as f:
        envelope = json.load(f)
    with tempfile.TemporaryDirectory() as tmp_dir:
        tmp_path = os.path.join(tmp_dir, f"{name}.json")
        if envelope.get("name"):
            envelope["name"] = name
            with open(tmp_path, "w", encoding="utf-8") as f:
                json.dump(envelope, f)
        else:
            shutil.copyfile(path, tmp_path)
        yield tmp_path


# A placeholder standing alone as a JSON value carries quotes that must go with
# it ('"{{channel:x}}"' -> 1048581); one embedded in a string keeps its quotes
# ('"y1---{{channel:x}}"' -> '"y1---1048581"'). Quoted first so the inline form
# never strands a numeric key inside quotes.
_QUOTED_CHANNEL_PLACEHOLDER = re.compile(r'"\{\{channel:([^}"]+)\}\}"')
_INLINE_CHANNEL_PLACEHOLDER = re.compile(r"\{\{channel:([^}\"]+)\}\}")


def resolve_channel_placeholders(client: sy.Synnax, text: str) -> str:
    """Substitute ``{{channel:<path>}}`` placeholders with live channel keys.

    Fixtures must not pin numeric channel keys: built-in channels shift keys
    across Core versions as new ones are added.

    :param client: The Synnax client to resolve names through.
    :param text: Raw fixture JSON text.
    :returns: The text with each placeholder replaced by the channel's key.
    :raises NotFoundError: If no channel is at a path.
    """

    def key(m: re.Match[str]) -> str:
        return str(client.channels.retrieve(m.group(1)).key)

    return _INLINE_CHANNEL_PLACEHOLDER.sub(
        key, _QUOTED_CHANNEL_PLACEHOLDER.sub(key, text)
    )


def escape_role_name(text: str) -> str:
    """Escape text for a regex that matches a role name in get_by_role.

    Playwright writes a role name pattern between slashes and does not escape a "/"
    in it, so an unescaped "/" ends the pattern and makes the selector invalid.
    """
    return re.escape(text).replace("/", r"\/")


def get_fixture_path(filename: str) -> str:
    """Get the full path for a test fixture file.

    :param filename: Name of the fixture file (e.g., "test_valve.svg")
    :returns: Full path to the fixture file.
    :raises FileNotFoundError: If the fixture file doesn't exist.
    """
    path = os.path.join(_FIXTURES_DIR, filename)
    if not os.path.exists(path):
        raise FileNotFoundError(f"Test fixture not found: {path}")
    return path


def hold(duration: sy.CrudeTimeSpan, *, reason: str) -> None:
    """Block for a fixed duration.

    This is the one sleep that tests may call. Use it only when a test needs the time
    itself: to check that nothing changes over a window, to pace writes, or to sample
    for a set period. To wait for a condition, poll with a helper such as wait_for_eq.

    :param duration: The time to block. A float or int is a number of seconds.
    :param reason: Why the test needs a fixed time and not a condition. It is required
        so that every fixed wait states its purpose where a reviewer reads the call.
    :raises ValueError: If reason is blank.
    """
    if not reason.strip():
        raise ValueError("hold needs a reason")
    sy.sleep(duration)


def read_latest_value(client: sy.Synnax, channel_name: str) -> float | None:
    """Read the latest sample written to a channel, or None if none arrived.

    Retries with short delays: an empty read_latest falls back to a read over
    the last three seconds, three times, absorbing CI resource stalls.

    :param client: The Synnax client to read through.
    :param channel_name: The channel to read.
    :returns: The latest sample as a float, or None.
    :raises RuntimeError: If a read fails.
    """
    try:
        for attempt in range(3):
            latest = client.read_latest(channel_name)
            if len(latest) > 0:
                return to_float(latest[-1])
            now = sy.Timestamp.now()
            recent_range = sy.TimeRange(now - sy.TimeSpan.SECOND * 3, now)
            frame = client.read(recent_range, channel_name)
            if len(frame) > 0:
                return to_float(frame[-1])
            if attempt < 2:
                sy.sleep(0.2)
        return None
    except Exception as e:
        raise RuntimeError(f'Could not get value for channel "{channel_name}"') from e


def _create(
    client: sy.Synnax,
    channels: list[sy.Channel],
    group: sy.group.Key | None,
) -> list[sy.Channel]:
    """Create (or retrieve) channels, in the folder group when it is given."""
    created: list[sy.Channel] = client.channels.create(
        channels, retrieve_if_name_exists=True
    )
    if group is None:
        return created
    # A name is unique in the Core, so a stored channel can sit in a different folder.
    elsewhere = [ch for ch in created if ch.group != group]
    if elsewhere:
        client.channels.set_group([ch.key for ch in elsewhere], group)
        for ch in elsewhere:
            ch.group = group
    return created


def create_time_index(
    client: sy.Synnax,
    name: str,
    *,
    group: sy.group.Key | None = None,
) -> sy.Channel:
    """Create (or retrieve) a timestamp index channel, in the folder group if given."""
    index = sy.Channel(
        name=name, data_type=sy.DataType.TIMESTAMP, is_index=True, group=group
    )
    return _create(client, [index], group)[0]


def create_virtual_channel(
    client: sy.Synnax,
    name: str,
    *,
    data_type: sy.DataType = sy.DataType.FLOAT32,
    group: sy.group.Key | None = None,
) -> sy.Channel:
    """Create (or retrieve) a virtual channel, in the folder group if given."""
    channel = sy.Channel(name=name, data_type=data_type, virtual=True, group=group)
    return _create(client, [channel], group)[0]


def create_virtual_channels(
    client: sy.Synnax,
    specs: list[tuple[str, sy.DataType]],
    *,
    group: sy.group.Key | None = None,
) -> list[sy.Channel]:
    """Create (or retrieve) many virtual channels, in the folder group if given."""
    channels = [
        sy.Channel(name=name, data_type=data_type, virtual=True, group=group)
        for name, data_type in specs
    ]
    return _create(client, channels, group)


def create_indexed_channel(
    client: sy.Synnax,
    name: str,
    *,
    data_type: sy.DataType,
    index_key: int,
    group: sy.group.Key | None = None,
) -> sy.Channel:
    """Create (or retrieve) a channel on an index, in the folder group if given."""
    channel = sy.Channel(name=name, data_type=data_type, index=index_key, group=group)
    return _create(client, [channel], group)[0]


def create_indexed_channels(
    client: sy.Synnax,
    names: list[str],
    *,
    index_key: int,
    data_type: sy.DataType = sy.DataType.FLOAT32,
    group: sy.group.Key | None = None,
) -> list[sy.Channel]:
    """Create (or retrieve) many channels on one index, in the folder group if given."""
    channels = [
        sy.Channel(name=name, data_type=data_type, index=index_key, group=group)
        for name in names
    ]
    return _create(client, channels, group)


def create_indexed_pair(
    client: sy.Synnax,
    name: str,
    *,
    data_type: sy.DataType = sy.DataType.FLOAT64,
    group: sy.group.Key | None = None,
) -> sy.Channel:
    """Create a time index channel and a data channel indexed to it.

    The index channel is named ``{name}_time``. Returns the data channel.
    """
    idx = create_time_index(client, f"{name}_time", group=group)
    return create_indexed_channel(
        client, name, data_type=data_type, index_key=idx.key, group=group
    )


def assert_link_format(
    link: str, *, resource_type: str, resource_id: str | None = None
) -> None:
    """Assert that a web link from the browser Console names the expected resource.

    A web link is the Console's address with the resource's type and key as the query
    parameters ``type`` and ``key``.

    :param link: The link to validate.
    :param resource_type: The resource type (e.g., "lineplot", "log", "channel").
    :param resource_id: Optional specific resource ID to match. If None, validates as
        UUID.
    """
    url = urlparse(link)
    assert url.scheme in ("http", "https"), f"Link should be a web address: {link}"
    params = parse_qs(url.query)
    actual_type = params.get("type", [""])[0]
    actual_id = params.get("key", [""])[0]

    assert actual_type == resource_type, (
        f"Resource type should be '{resource_type}', got: {actual_type}"
    )

    if resource_id is not None:
        assert actual_id == resource_id, (
            f"Resource ID should be '{resource_id}', got: {actual_id}"
        )
    else:
        try:
            uuid.UUID(actual_id)
        except ValueError:
            raise AssertionError(
                f"Resource ID should be a valid UUID, got: {actual_id}"
            ) from None


_JSON_OBJECT: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])


def read_json_object(path: str) -> dict[str, JsonValue]:
    """Read a JSON file that holds an object.

    :raises pydantic.ValidationError: If the file does not hold a JSON object.
    """
    with open(path, encoding="utf-8") as f:
        return _JSON_OBJECT.validate_json(f.read())


def assert_envelope(
    exported: dict[str, JsonValue],
    *,
    envelope_type: str,
    min_version: int,
    name: str | None = None,
) -> None:
    """Assert that a server-side export has the portable envelope shape.

    :param exported: The decoded export JSON.
    :param envelope_type: The expected envelope type (e.g., "lineplot", "schematic").
    :param min_version: Floor for the envelope version — a floor, not an exact match, so
        server-side version bumps don't break export tests.
    :param name: Optional resource name the envelope must carry.
    """
    assert exported.get("type") == envelope_type, (
        f"Envelope type should be {envelope_type!r}, got {exported.get('type')!r}"
    )
    version = exported.get("version")
    assert isinstance(version, int) and version >= min_version, (
        f"Envelope version should be an int >= {min_version}, got {version!r}"
    )
    assert "key" not in exported, (
        "Server-side export strips the resource key from the portable envelope"
    )
    if name is not None:
        assert exported.get("name") == name, (
            f"Envelope name should be {name!r}, got {exported.get('name')!r}"
        )
