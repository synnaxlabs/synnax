#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from synnax import log, text
from synnax.exceptions import NotFoundError
from x.strings import random_name


class TestLog:
    def test_round_trip(self) -> None:
        """Should parse channel entries and dump them back unchanged."""
        lg = log.Log.model_validate(
            {
                "name": "Events",
                "channels": [
                    {"channel": 1, "color": {"type": "fixed", "value": "#00ff00"}}
                ],
            }
        )
        entry = lg.channels[0]
        assert entry.precision is None
        assert entry.notation == "standard"
        assert entry.timestamp_config == log.TimestampConfig(
            format="preciseDate", time_zone="local"
        )
        assert log.Log.model_validate_json(lg.model_dump_json()) == lg

    def test_text_defaults(self) -> None:
        """Should give the text the Label style and no color of its own."""
        lg = log.Log(name="Events")
        assert lg.text_style == text.NamedRef(
            key=UUID("53b88f4a-efdf-4134-8473-fe70bbf77182")
        )
        assert lg.text_color is None

    def test_precision_bounds(self) -> None:
        """Should reject a precision above the float64 limit."""
        with pytest.raises(ValidationError):
            log.ChannelEntry.model_validate(
                {
                    "channel": 1,
                    "color": {"type": "fixed", "value": "#00ff00"},
                    "precision": 18,
                }
            )

    def test_resource_id(self) -> None:
        """Should build the resource ID of a log."""
        key = uuid4()
        assert log.resource_id(key).type == log.TYPE_RESOURCE_ID.type
        assert log.resource_id(key).key == str(key)
        lg = log.Log(name="Events")
        assert hash(lg) == hash(lg.key)


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"Log Project {uuid4()}")


@pytest.mark.log
class TestClient:
    def test_create(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a single log with default display configuration."""
        log = client.logs.create(sy.Log(name="Test Log", project=project.key))
        assert log.name == "Test Log"
        assert log.project == project.key
        assert log.channels == []
        assert log.timestamp_precision == 3
        assert not log.channel_names_hidden
        assert not log.timestamps_hidden

    def test_create_zero_timestamp_precision(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should keep an explicit timestamp precision of 0."""
        log = client.logs.create(
            sy.Log(name="Seconds", timestamp_precision=0, project=project.key)
        )
        assert client.logs.retrieve(key=log.key).timestamp_precision == 0

    def test_create_from_name(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create an empty log from a name."""
        log = client.logs.create(name="Named", project=project.key)
        assert log.name == "Named"
        assert log.channels == []

    def test_create_multiple(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create multiple logs."""
        logs = client.logs.create(
            [
                sy.Log(name="Log 1", project=project.key),
                sy.Log(name="Log 2", project=project.key),
            ]
        )
        assert [log.name for log in logs] == ["Log 1", "Log 2"]

    def test_create_with_channels(
        self,
        client: sy.Synnax,
        project: sy.Project,
        virtual_channel: sy.Channel,
    ) -> None:
        """Should keep the channel entries of a created log."""
        entry = sy.log.ChannelEntry(
            channel=virtual_channel.key,
            color=sy.color.FixedRef(value=sy.color.Color("#FF0000")),
            alias="pressure",
            timestamp_config=sy.log.TimestampConfig(format="ISO", time_zone="UTC"),
        )
        log = client.logs.create(
            sy.Log(
                name="Channels",
                channels=[entry],
                timestamp_precision=2,
                project=project.key,
            ),
        )
        retrieved = client.logs.retrieve(key=log.key)
        assert retrieved.channels == [entry]
        assert retrieved.timestamp_precision == 2

    def test_create_default_timestamp_config(
        self,
        client: sy.Synnax,
        project: sy.Project,
        virtual_channel: sy.Channel,
    ) -> None:
        """Should store the default timestamp config of a channel entry."""
        entry = sy.log.ChannelEntry(channel=virtual_channel.key)
        log = client.logs.create(
            sy.Log(name="Default", channels=[entry], project=project.key)
        )
        timestamp = client.logs.retrieve(key=log.key).channels[0].timestamp_config
        assert timestamp == sy.log.TimestampConfig(
            format="preciseDate", time_zone="local"
        )

    def test_retrieve_by_key(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should retrieve a log by key."""
        created = client.logs.create(sy.Log(name="Retrieve Me", project=project.key))
        retrieved = client.logs.retrieve(key=created.key)
        assert retrieved == created

    def test_dispatch_add_channel(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should add a channel once with the default display configuration."""
        lg = client.logs.create(name="Add", project=project.key)
        add = log.add_channel(log.AddChannelPayload(channel=virtual_channel.key))
        client.logs.dispatch(lg.key, [add, add])
        assert client.logs.retrieve(key=lg.key).channels == [
            log.ChannelEntry(channel=virtual_channel.key)
        ]

    def test_dispatch_remove_channel(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should remove a channel from a log."""
        lg = client.logs.create(name="Remove", project=project.key)
        ch = virtual_channel.key
        client.logs.dispatch(
            lg.key,
            [
                log.add_channel(log.AddChannelPayload(channel=ch)),
                log.remove_channel(log.RemoveChannelPayload(channel=ch)),
            ],
        )
        assert client.logs.retrieve(key=lg.key).channels == []

    def test_dispatch_channel_fields(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should set the display fields of a channel."""
        lg = client.logs.create(name="Edit", project=project.key)
        ch = virtual_channel.key
        color = sy.color.FixedRef(value=sy.Color("#FF0000"))
        client.logs.dispatch(
            lg.key,
            [
                log.add_channel(log.AddChannelPayload(channel=ch)),
                log.set_channel_color(
                    log.SetChannelColorPayload(channel=ch, color=color)
                ),
                log.set_channel_alias(
                    log.SetChannelAliasPayload(channel=ch, alias="pressure")
                ),
                log.set_channel_notation(
                    log.SetChannelNotationPayload(channel=ch, notation="scientific")
                ),
                log.set_channel_precision(
                    log.SetChannelPrecisionPayload(channel=ch, precision=3)
                ),
                log.set_channel_timestamp_format(
                    log.SetChannelTimestampFormatPayload(channel=ch, format="ISO")
                ),
                log.set_channel_timestamp_time_zone(
                    log.SetChannelTimestampTimeZonePayload(channel=ch, time_zone="UTC")
                ),
            ],
        )
        [entry] = client.logs.retrieve(key=lg.key).channels
        assert entry.color == color
        assert entry.alias == "pressure"
        assert entry.notation == "scientific"
        assert entry.precision == 3
        assert entry.timestamp_config == log.TimestampConfig(
            format="ISO", time_zone="UTC"
        )

    def test_dispatch_clear_channel_precision(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should clear the precision of a channel when it is absent."""
        lg = client.logs.create(name="Clear", project=project.key)
        ch = virtual_channel.key
        client.logs.dispatch(
            lg.key,
            [
                log.add_channel(log.AddChannelPayload(channel=ch)),
                log.set_channel_precision(
                    log.SetChannelPrecisionPayload(channel=ch, precision=2)
                ),
                log.set_channel_precision(log.SetChannelPrecisionPayload(channel=ch)),
            ],
        )
        assert client.logs.retrieve(key=lg.key).channels[0].precision is None

    def test_dispatch_set_channel_entry(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should add a channel entry, then replace it in place."""
        lg = client.logs.create(name="Entry", project=project.key)
        entry = log.ChannelEntry(channel=virtual_channel.key, alias="first")
        client.logs.dispatch(
            lg.key, log.set_channel_entry(log.SetChannelEntryPayload(entry=entry))
        )
        assert client.logs.retrieve(key=lg.key).channels == [entry]
        replaced = entry.model_copy(update={"alias": "second", "precision": 4})
        client.logs.dispatch(
            lg.key, log.set_channel_entry(log.SetChannelEntryPayload(entry=replaced))
        )
        assert client.logs.retrieve(key=lg.key).channels == [replaced]

    def test_dispatch_swap_channel(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should replace a channel and keep its display configuration."""
        other = client.channels.create(
            name=f"test_{random_name()}_swap",
            virtual=True,
            data_type=sy.DataType.FLOAT64,
        )
        lg = client.logs.create(name="Swap", project=project.key)
        ch = virtual_channel.key
        client.logs.dispatch(
            lg.key,
            [
                log.add_channel(log.AddChannelPayload(channel=ch)),
                log.set_channel_alias(
                    log.SetChannelAliasPayload(channel=ch, alias="kept")
                ),
                log.swap_channel(log.SwapChannelPayload(from_=ch, to=other.key)),
            ],
        )
        [entry] = client.logs.retrieve(key=lg.key).channels
        assert entry.channel == other.key
        assert entry.alias == "kept"

    def test_dispatch_display_settings(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should set the timestamp precision, hidden flags, and time zone."""
        lg = client.logs.create(name="Display", project=project.key)
        client.logs.dispatch(
            lg.key,
            [
                log.set_timestamp_precision(
                    log.SetTimestampPrecisionPayload(timestamp_precision=6)
                ),
                log.set_channel_names_hidden(
                    log.SetChannelNamesHiddenPayload(channel_names_hidden=True)
                ),
                log.set_timestamps_hidden(
                    log.SetTimestampsHiddenPayload(timestamps_hidden=True)
                ),
                log.set_time_zone(log.SetTimeZonePayload(time_zone="UTC")),
            ],
        )
        res = client.logs.retrieve(key=lg.key)
        assert res.timestamp_precision == 6
        assert res.channel_names_hidden
        assert res.timestamps_hidden
        assert res.time_zone == "UTC"

    def test_dispatch_missing_channel(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should leave a log unchanged when it does not show the channel."""
        lg = client.logs.create(name="Missing", project=project.key)
        payload = log.SetChannelAliasPayload(
            channel=virtual_channel.key, alias="ignored"
        )
        client.logs.dispatch(lg.key, log.set_channel_alias(payload))
        assert client.logs.retrieve(key=lg.key).channels == []

    def test_dispatch_missing_log(self, client: sy.Synnax) -> None:
        """Should raise when no log has the key."""
        with pytest.raises(NotFoundError):
            client.logs.rename(uuid4(), "Missing")

    def test_delete_missing(self, client: sy.Synnax) -> None:
        """Should not raise when deleting a log that does not exist."""
        client.logs.delete(uuid4())
