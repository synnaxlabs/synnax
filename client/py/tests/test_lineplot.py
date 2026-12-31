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
from synnax import lineplot, ranger, text
from tests.channel import create_stored
from x import telem


class TestLinePlot:
    def test_defaults(self) -> None:
        """Should create a plot with default axes from only a name."""
        p = lineplot.LinePlot(name="Pressure")
        assert p.axes.y1.key == "y1"
        assert p.axes.y1.label_direction == "y"
        assert p.axes.x1.label_direction == "x"
        assert p.legend.position.root.x == "left"
        assert p.title.text_style == text.NamedRef(
            key=UUID("d0db7361-03b0-458d-9949-a09db6eee12a")
        )
        assert p.title.text_color is None
        assert p.channels.x1 is None
        assert p.axes.x1.kind == lineplot.TimeXAxisKind()
        assert p.ranges == []

    def test_round_trip(self) -> None:
        """Should parse lines, rules, and ranges and dump them back unchanged."""
        range_key = uuid4()
        p = lineplot.LinePlot.model_validate(
            {
                "name": "Pressure",
                "channels": {"x1": 1, "y1": [2, 3]},
                "lines": [
                    {
                        "key": str(uuid4()),
                        "y_axis": "y1",
                        "y_channel": 2,
                        "color": {"type": "fixed", "value": "#ff0000"},
                        "detail": "high",
                    }
                ],
                "rules": [
                    {"key": "max", "label": "Max", "axis": "y1", "position": 100}
                ],
                "ranges": [
                    {"variant": "key", "key": str(range_key)},
                    {
                        "variant": "window",
                        "window": {"variant": "dynamic", "time_span": 5},
                    },
                ],
            }
        )
        assert p.channels.y1 == [2, 3]
        assert p.lines[0].detail == "high"
        assert p.lines[0].color == sy.color.FixedRef(value=sy.color.Color("#ff0000"))
        assert p.channels.x1 == 1
        assert p.axes.x1.kind == lineplot.TimeXAxisKind()
        assert p.rules[0].line_width == 1
        assert p.ranges[0] == ranger.KeyRef(key=range_key)
        assert p.ranges[1] == ranger.WindowRef(
            window=telem.DynamicWindow(time_span=telem.TimeSpan(5))
        )
        assert lineplot.LinePlot.model_validate_json(p.model_dump_json()) == p

    def test_static_window_range(self) -> None:
        """Should select a static window range by its variant."""
        p = lineplot.LinePlot.model_validate(
            {
                "name": "Pressure",
                "ranges": [
                    {
                        "variant": "window",
                        "window": {
                            "variant": "static",
                            "time_range": {"start": 1, "end": 2},
                        },
                    }
                ],
            }
        )
        ref = p.ranges[0]
        assert isinstance(ref, ranger.WindowRef)
        assert isinstance(ref.window, telem.StaticWindow)

    def test_invalid_axis(self) -> None:
        """Should reject a rule on an unknown axis."""
        with pytest.raises(ValidationError):
            lineplot.Rule.model_validate(
                {"key": "a", "label": "A", "axis": "z1", "position": 0}
            )

    def test_small_tick_spacing(self) -> None:
        """Should reject a tick spacing below the least of the axis."""
        with pytest.raises(ValidationError):
            lineplot.XAxis(key="x1", tick_spacing=49)
        with pytest.raises(ValidationError):
            lineplot.YAxis(key="y1", tick_spacing=14)
        assert lineplot.YAxis(key="y1", tick_spacing=15).tick_spacing == 15

    def test_resource_id(self) -> None:
        """Should build the resource ID of a line plot."""
        key = uuid4()
        assert lineplot.resource_id(key).type == lineplot.TYPE_RESOURCE_ID.type
        assert lineplot.resource_id(key).key == str(key)
        p = lineplot.LinePlot(name="Pressure")
        assert hash(p) == hash(p.key)


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"Line Plot Project {uuid4()}")


@pytest.mark.lineplot
class TestClient:
    def test_create(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a line plot from a name."""
        p = client.line_plots.create(name="Plot", project=project.key)
        assert p.name == "Plot"
        assert p.project == project.key
        assert client.line_plots.retrieve(key=p.key).name == "Plot"

    def test_create_from_object(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a line plot from a LinePlot object and keep its fields."""
        p = client.line_plots.create(
            sy.LinePlot(
                name="Configured",
                title=sy.lineplot.Title(visible=True),
                rules=[
                    sy.lineplot.Rule(key="r1", label="Limit", axis="y1", position=10)
                ],
                project=project.key,
            ),
        )
        retrieved = client.line_plots.retrieve(key=p.key)
        assert retrieved.title.visible
        assert retrieved.rules[0].label == "Limit"
        assert retrieved.rules[0].position == 10

    def test_create_multiple(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create multiple line plots."""
        plots = client.line_plots.create(
            [
                sy.LinePlot(name="Multi 1", project=project.key),
                sy.LinePlot(name="Multi 2", project=project.key),
            ],
        )
        assert [p.name for p in plots] == ["Multi 1", "Multi 2"]

    def test_set_x_channel(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should build the x-axis kind from the data type of the channel."""
        idx = create_stored(client, sy.DataType.TIMESTAMP)
        data = create_stored(client, sy.DataType.FLOAT32)
        p = client.line_plots.create(name="X", project=project.key)
        client.line_plots.set_x_channel(p.key, data.key)
        retrieved = client.line_plots.retrieve(key=p.key)
        assert retrieved.channels.x1 == data.key
        assert retrieved.axes.x1.kind == lineplot.ValueXAxisKind()
        client.line_plots.set_x_channel(p.key, idx.key)
        retrieved = client.line_plots.retrieve(key=p.key)
        assert retrieved.axes.x1.kind == lineplot.TimeXAxisKind()
        client.line_plots.set_x_channel(p.key)
        assert client.line_plots.retrieve(key=p.key).channels.x1 is None

    def test_set_x_channel_not_found(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should raise a NotFoundError for a channel that does not exist."""
        p = client.line_plots.create(name="Missing", project=project.key)
        with pytest.raises(sy.NotFoundError):
            client.line_plots.set_x_channel(p.key, 1 << 30)
        assert client.line_plots.retrieve(key=p.key).channels.x1 is None

    def test_set_x_channel_keeps_time_mode(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should keep the time mode of a plot when the channel is a timestamp."""
        idx = create_stored(client, sy.DataType.TIMESTAMP)
        p = sy.LinePlot(name="Relative", project=project.key)
        p.axes.x1.kind = lineplot.TimeXAxisKind(mode="relative")
        p = client.line_plots.create(p)
        client.line_plots.set_x_channel(p.key, idx.key)
        retrieved = client.line_plots.retrieve(key=p.key)
        assert retrieved.channels.x1 == idx.key
        assert retrieved.axes.x1.kind == lineplot.TimeXAxisKind(mode="relative")

    def test_dispatch(
        self, client: sy.Synnax, project: sy.Project, virtual_channel: sy.Channel
    ) -> None:
        """Should apply several actions to a line plot."""
        p = client.line_plots.create(name="Edit", project=project.key)
        ch = virtual_channel.key
        client.line_plots.dispatch(
            p.key,
            [
                lineplot.add_channel(
                    lineplot.AddChannelPayload(axis_key="y2", channel=ch)
                ),
                lineplot.set_axis_label(
                    lineplot.SetAxisLabelPayload(key="y2", label="Pressure")
                ),
                lineplot.set_axis_units(
                    lineplot.SetAxisUnitsPayload(key="y2", units="bar")
                ),
                lineplot.set_title_visible(
                    lineplot.SetTitleVisiblePayload(visible=True)
                ),
            ],
        )
        got = client.line_plots.retrieve(key=p.key)
        assert got.channels.y2 == [ch]
        assert [line.y_channel for line in got.lines] == [ch]
        assert got.axes.y2.label == "Pressure"
        assert got.axes.y2.units == "bar"
        assert got.title.visible
