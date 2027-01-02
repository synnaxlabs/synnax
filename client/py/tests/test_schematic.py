#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import zipfile
from pathlib import Path
from typing import Any, get_args
from uuid import uuid4

import pytest
from pydantic import BaseModel, TypeAdapter, ValidationError

import freighter
import synnax as sy
from synnax import color, group, schematic
from synnax.exceptions import NotFoundError
from synnax.schematic import symbol
from x import spatial
from x.testutil import assert_eventually


def variants(union: Any) -> list[type[BaseModel]]:
    return list(get_args(get_args(union)[0]))


def defaults_only(cls: type[BaseModel]) -> bool:
    return all(not f.is_required() for f in cls.model_fields.values())


NODE = TypeAdapter(schematic.NodeConfig)
EDGE = TypeAdapter(schematic.EdgeConfig)


class TestSchematic:
    def test_defaults(self) -> None:
        """Should create an empty, editable schematic from only a name."""
        s = schematic.Schematic(name="Tank")
        assert s.nodes == []
        assert s.edges == []

    def test_round_trip(self) -> None:
        """Should parse nodes and edges with their configs and dump them unchanged."""
        s = schematic.Schematic.model_validate(
            {
                "name": "Tank",
                "nodes": [
                    {
                        "key": "valve",
                        "position": {"x": 10, "y": 20},
                        "config": {
                            "variant": "symbol",
                            "spec": {"type": "builtin", "name": "solenoid_valve"},
                        },
                    },
                    {
                        "key": "tank",
                        "position": {"x": 50, "y": 20},
                        "z_index": 2,
                        "config": {"variant": "tank"},
                    },
                ],
                "edges": [
                    {
                        "key": "pipe",
                        "source": {"node": "valve", "param": "right"},
                        "target": {"node": "tank", "param": "left"},
                        "config": {"variant": "pipe"},
                    }
                ],
            }
        )
        assert isinstance(s.nodes[0].config, schematic.SymbolNodeConfig)
        assert isinstance(s.nodes[1].config, schematic.TankNodeConfig)
        assert isinstance(s.edges[0].config, schematic.PipeEdgeConfig)
        assert schematic.Schematic.model_validate_json(s.model_dump_json()) == s

    def test_unknown_variant(self) -> None:
        """Should reject a config with an unknown variant."""
        with pytest.raises(ValidationError):
            schematic.Schematic.model_validate(
                {
                    "name": "Tank",
                    "nodes": [
                        {
                            "key": "a",
                            "position": {"x": 0, "y": 0},
                            "config": {"variant": "teleporter"},
                        }
                    ],
                }
            )

    def test_node_without_config(self) -> None:
        """Should reject a node that holds no config."""
        with pytest.raises(ValidationError):
            schematic.Schematic.model_validate(
                {"name": "Tank", "nodes": [{"key": "a", "position": {"x": 0, "y": 0}}]}
            )

    def test_node_unlocked(self) -> None:
        """Should default a node to unlocked."""
        node = schematic.Node.model_validate(
            {
                "key": "g",
                "position": {"x": 0, "y": 0},
                "config": {"variant": "group_box"},
            }
        )
        assert node.locked is False

    def test_edge_rank(self) -> None:
        """Should default an edge to the default rank."""
        edge = schematic.Edge.model_validate(
            {
                "key": "e",
                "source": {"node": "a", "param": "o"},
                "target": {"node": "b", "param": "i"},
                "config": {"variant": "pipe"},
            }
        )
        assert edge.z_index == 0

    def test_hash(self) -> None:
        """Should hash a schematic by its key."""
        s = schematic.Schematic(name="Tank")
        assert hash(s) == hash(s.key)

    def test_resource_id(self) -> None:
        """Should build the resource ID of a schematic."""
        key = uuid4()
        id = schematic.resource_id(key)
        assert id.type == schematic.TYPE_RESOURCE_ID.type == "schematic"
        assert id.key == str(key)


class TestNodeConfig:
    @pytest.mark.parametrize(
        "cls",
        [c for c in variants(schematic.NodeConfig) if defaults_only(c)],
        ids=lambda c: c.__name__,
    )
    def test_dispatch(self, cls: type[BaseModel]) -> None:
        """Should select each node variant by its discriminator."""
        variant = cls.model_fields["variant"].default
        config = NODE.validate_python({"variant": variant})
        assert type(config) is cls
        assert NODE.validate_json(NODE.dump_json(config)) == config

    def test_color_refs(self) -> None:
        """Should keep a named and a fixed color reference on a look color."""
        key = uuid4()
        config = NODE.validate_python(
            {
                "variant": "box",
                "stroke_color": {"type": "named", "key": str(key)},
                "fill_color": {"type": "fixed", "value": "#ff0000"},
            }
        )
        assert isinstance(config, schematic.BoxNodeConfig)
        assert config.stroke_color == sy.color.NamedRef(key=key)
        assert config.fill_color == sy.color.FixedRef(value=sy.color.Color("#ff0000"))
        assert NODE.validate_json(NODE.dump_json(config)) == config

    def test_label(self) -> None:
        """Should default a label to shown, with no text of its own."""
        config = NODE.validate_python({"variant": "tank"})
        assert isinstance(config, schematic.TankNodeConfig)
        assert config.label.text == ""
        assert config.label.hidden is False


class TestEdgeConfig:
    @pytest.mark.parametrize(
        "cls", variants(schematic.EdgeConfig), ids=lambda c: c.__name__
    )
    def test_dispatch(self, cls: type[BaseModel]) -> None:
        """Should select each edge variant by its discriminator."""
        variant = cls.model_fields["variant"].default
        assert type(EDGE.validate_python({"variant": variant})) is cls

    def test_segments(self) -> None:
        """Should keep the segments of a segmented edge."""
        config = EDGE.validate_python(
            {"variant": "pipe", "segments": [{"direction": "x", "length": 10}]}
        )
        assert config.segments == [schematic.Segment(direction="x", length=10)]


class TestSymbol:
    def test_round_trip(self) -> None:
        """Should parse a symbol spec and dump it back unchanged."""
        s = symbol.Symbol.model_validate(
            {
                "name": "Pump",
                "data": {
                    "drawing": {"type": "svg", "markup": "<svg/>"},
                    "parts": [{"key": "body", "name": "Body", "selectors": ["#b"]}],
                    "states": [
                        {"type": "enumeration", "key": "active", "name": "Active"}
                    ],
                    "looks": [
                        {
                            "key": "on",
                            "part": "body",
                            "when": {
                                "type": "equals",
                                "state": "active",
                                "values": [1],
                            },
                            "fill": {"type": "entry", "state": "active"},
                            "stroke": {"type": "contrast", "state": "active"},
                        }
                    ],
                    "handles": [
                        {
                            "key": "in",
                            "position": {"x": 0, "y": 0.5},
                            "orientation": "left",
                        }
                    ],
                },
            }
        )
        assert s.data.parts[0].selectors == ["#b"]
        assert isinstance(s.data.states[0], symbol.EnumerationState)
        assert s.data.looks[0].when == symbol.EqualsCondition(
            state="active", values=[1]
        )
        assert s.data.looks[0].fill == symbol.EntryPaint(state="active")
        assert s.data.looks[0].stroke == symbol.ContrastPaint(state="active")
        assert s.data.handles[0].orientation == "left"
        assert s.data.scale == 1
        assert symbol.Symbol.model_validate_json(s.model_dump_json()) == s
        assert hash(s) == hash(s.key)

    def test_empty_svg(self) -> None:
        """Should reject a symbol spec with empty SVG markup."""
        with pytest.raises(ValidationError):
            symbol.Spec(drawing=symbol.SVGDrawing(markup=""))

    def test_motion_from_by_name(self) -> None:
        """Should build a motion from the Python name of its from field."""
        rotate = symbol.RotateMotion(state="active", from_=0, to=90)
        move = symbol.MoveMotion(
            state="active", from_=spatial.XY(x=0, y=0), to=spatial.XY(x=1, y=1)
        )
        assert rotate.model_dump(by_alias=True)["from"] == 0
        assert move.from_ == spatial.XY(x=0, y=0)

    def test_resource_id(self) -> None:
        """Should build the resource ID of a symbol."""
        key = uuid4()
        assert symbol.resource_id(key).type == symbol.TYPE_RESOURCE_ID.type
        assert symbol.resource_id(key).key == str(key)


class TestDefaults:
    def test_channel(self) -> None:
        """Should read an omitted channel as 0."""
        config = NODE.validate_python({"variant": "readout"})
        assert isinstance(config, schematic.ReadoutNodeConfig)
        assert config.channel == 0

    def test_precision(self) -> None:
        """Should leave an omitted precision absent."""
        config = NODE.validate_python({"variant": "readout"})
        assert isinstance(config, schematic.ReadoutNodeConfig)
        assert config.precision is None

    def test_control_hidden(self) -> None:
        """Should show an omitted control state."""
        config = NODE.validate_python({"variant": "button"})
        assert isinstance(config, schematic.ButtonNodeConfig)
        assert config.command_channel == 0
        assert not config.control.hidden

    def test_cylinder_border_radius(self) -> None:
        """Should leave an omitted cylinder border radius absent."""
        config = NODE.validate_python({"variant": "cylinder"})
        assert isinstance(config, schematic.CylinderNodeConfig)
        assert config.border_radius is None

    def test_stroke_width(self) -> None:
        """Should leave an omitted shape stroke width absent."""
        config = NODE.validate_python({"variant": "circle"})
        assert isinstance(config, schematic.CircleNodeConfig)
        assert config.stroke_width is None

    def test_text_box_value(self) -> None:
        """Should give an omitted text box value the empty string."""
        config = NODE.validate_python({"variant": "text_box"})
        assert isinstance(config, schematic.TextBoxNodeConfig)
        assert config.value == ""

    def test_scale(self) -> None:
        """Should reject a scale that is not above 0."""
        with pytest.raises(ValidationError):
            NODE.validate_python(
                {
                    "variant": "symbol",
                    "spec": {"type": "builtin", "name": "valve"},
                    "scale": 0,
                }
            )

    def test_inline_size(self) -> None:
        """Should reject an inline size of 0."""
        with pytest.raises(ValidationError):
            NODE.validate_python({"variant": "readout", "inline_size": 0})

    def test_page(self) -> None:
        """Should default an omitted page to an unlinked schematic page."""
        config = NODE.validate_python({"variant": "off_page_reference"})
        assert isinstance(config, schematic.OffPageReferenceNodeConfig)
        assert config.page == schematic.Page(type="schematic", key="")


class TestBorderRadius:
    def test_shorthand(self) -> None:
        """Should expand a shorthand border radius on a node config."""
        config = NODE.validate_python({"variant": "cylinder", "border_radius": 4})
        assert isinstance(config, schematic.CylinderNodeConfig)
        assert config.border_radius is not None
        assert config.border_radius.top_left.x == 4


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"schematic-project-{uuid4()}")


@pytest.mark.schematic
class TestClient:
    def test_create(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a schematic from a name."""
        s = client.schematics.create(name="Test Schematic", project=project.key)
        assert s.name == "Test Schematic"
        assert s.project == project.key

    def test_create_from_object(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create a schematic from a Schematic object."""
        s = client.schematics.create(
            sy.Schematic(name="From Object", project=project.key)
        )
        assert s.name == "From Object"

    def test_diagram_round_trip(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should keep nodes, parents, and edges through create and copy."""
        diagram = sy.Schematic(
            project=project.key,
            name="Diagram",
            nodes=[
                schematic.Node(
                    key="a",
                    position=spatial.XY(x=10, y=20),
                    config=schematic.TextBoxNodeConfig(value="Inlet"),
                ),
                schematic.Node(
                    key="b",
                    position=spatial.XY(x=30, y=40),
                    z_index=2,
                    config=schematic.TankNodeConfig(),
                    parent="g",
                ),
                schematic.Node(
                    key="g",
                    position=spatial.XY(x=0, y=0),
                    config=schematic.GroupBoxNodeConfig(
                        fill_color=color.FixedRef(value=color.Color("#ff0000")),
                        padding=schematic.Padding(top=8, left=24),
                        layout=schematic.GridGroupLayout(columns=3, align="center"),
                    ),
                ),
            ],
            edges=[
                schematic.Edge(
                    key="e",
                    source=schematic.Handle(node="a", param="outlet"),
                    target=schematic.Handle(node="b", param="inlet"),
                    config=schematic.PipeEdgeConfig(),
                )
            ],
        )
        created = client.schematics.create(diagram)
        retrieved = client.schematics.retrieve(key=created.key)
        for s in (created, retrieved):
            assert s.nodes == diagram.nodes
            assert s.edges == diagram.edges

    def test_create_bad_parent(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should reject a node whose parent is not a group box."""
        diagram = sy.Schematic(
            project=project.key,
            name="Bad Parent",
            nodes=[
                schematic.Node(
                    key="a",
                    position=spatial.XY(x=0, y=0),
                    config=schematic.TankNodeConfig(),
                    parent="ghost",
                ),
            ],
        )
        with pytest.raises(sy.ValidationError, match="ghost is not a group box"):
            client.schematics.create(diagram)

    def test_create_shared_key(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should reject an edge whose key is the key of a node."""
        diagram = sy.Schematic(
            project=project.key,
            name="Shared Key",
            nodes=[
                schematic.Node(
                    key="a",
                    position=spatial.XY(x=0, y=0),
                    config=schematic.TankNodeConfig(),
                ),
                schematic.Node(
                    key="b",
                    position=spatial.XY(x=100, y=0),
                    config=schematic.TankNodeConfig(),
                ),
            ],
            edges=[
                schematic.Edge(
                    key="a",
                    source=schematic.Handle(node="a", param="outlet"),
                    target=schematic.Handle(node="b", param="inlet"),
                    config=schematic.PipeEdgeConfig(),
                )
            ],
        )
        with pytest.raises(
            sy.ValidationError,
            match=r'the key "a" of edges\.0 is the key of another element',
        ):
            client.schematics.create(diagram)

    def test_create_multiple(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create multiple schematics."""
        schematics = client.schematics.create(
            [
                sy.Schematic(name="Multi 1", project=project.key),
                sy.Schematic(name="Multi 2", project=project.key),
            ],
        )
        assert [s.name for s in schematics] == ["Multi 1", "Multi 2"]

    def test_retrieve_by_key(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should retrieve a schematic by key."""
        created = client.schematics.create(name="Retrieve Me", project=project.key)
        retrieved = client.schematics.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.name == "Retrieve Me"

    def test_retrieve_by_keys(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should retrieve multiple schematics by keys."""
        s1 = client.schematics.create(name="Schematic A", project=project.key)
        s2 = client.schematics.create(name="Schematic B", project=project.key)
        retrieved = client.schematics.retrieve(keys=[s1.key, s2.key])
        assert {s.key for s in retrieved} == {s1.key, s2.key}

    def test_retrieve_by_project(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should retrieve only the schematics the project owns."""
        a = client.schematics.create(name="Child A", project=project.key)
        b = client.schematics.create(name="Child B", project=project.key)
        other = client.projects.create(name=f"Other Project {uuid4()}")
        client.schematics.create(name="Other", project=other.key)
        retrieved = client.schematics.retrieve(projects=[project.key])
        assert {s.key for s in retrieved} == {a.key, b.key}

    def test_retrieve_by_group(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should filter the schematics by group."""
        made = client.schematics.create(name="Ungrouped", project=project.key)
        g = client.groups.create("Empty", parent=sy.project.resource_id(project.key))
        assert client.schematics.retrieve(groups=g.key) == []
        ungrouped = client.schematics.retrieve(projects=project.key, grouped=False)
        assert [r.key for r in ungrouped] == [made.key]
        assert client.schematics.retrieve(projects=project.key, grouped=True) == []

    def test_retrieve_where(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should keep the schematics that match the where and the other filters."""
        a = client.schematics.create(name="A", project=project.key)
        b = client.schematics.create(name="B", project=project.key)
        where = schematic.Where(
            not_=schematic.Where(key=sy.filter.Set[schematic.Key](eq=a.key))
        )
        res = client.schematics.retrieve(where=where, keys=[a.key, b.key, uuid4()])
        assert [r.key for r in res] == [b.key]

    def test_retrieve_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when the key does not exist."""
        with pytest.raises(NotFoundError):
            client.schematics.retrieve(key=uuid4())

    def test_retrieve_key_list(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should return a list for a list of keys, even with one key."""
        a = client.schematics.create(name="A", project=project.key)
        res = client.schematics.retrieve(key=[a.key])
        assert [r.key for r in res] == [a.key]

    def test_retrieve_plain_key_beside_fields(
        self, client: sy.Synnax, project: sy.Project
    ) -> None:
        """Should return one schematic for a plain key beside other fields."""
        a = client.schematics.create(name="A", project=project.key)
        assert client.schematics.retrieve(key=a.key, not_={"key": uuid4()}).key == a.key
        with pytest.raises(NotFoundError, match=r"Found no schematic where .+"):
            client.schematics.retrieve(key=a.key, not_={"key": a.key})

    def test_retrieve_or(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should retrieve the schematics that match any filter in or_."""
        a = client.schematics.create(name="A", project=project.key)
        b = client.schematics.create(name="B", project=project.key)
        res = client.schematics.retrieve(or_=[{"key": a.key}, {"key": [b.key]}])
        assert {r.key for r in res} == {a.key, b.key}

    def test_rename(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should rename a schematic."""
        s = client.schematics.create(name="Before Rename", project=project.key)
        client.schematics.rename(s.key, "After Rename")
        assert client.schematics.retrieve(key=s.key).name == "After Rename"

    def test_dispatch(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should add nodes and an edge to a schematic, then move a node."""
        s = client.schematics.create(name="Edit", project=project.key)
        a = schematic.Node(
            key="a",
            position=spatial.XY(x=0, y=0),
            config=schematic.TextBoxNodeConfig(value="Inlet"),
        )
        b = schematic.Node(
            key="b", position=spatial.XY(x=100, y=0), config=schematic.TankNodeConfig()
        )
        edge = schematic.Edge(
            key="e",
            source=schematic.Handle(node="a", param="outlet"),
            target=schematic.Handle(node="b", param="inlet"),
            config=schematic.PipeEdgeConfig(),
        )
        moved = spatial.XY(x=200, y=50)
        client.schematics.dispatch(
            s.key,
            [
                schematic.set_node(schematic.SetNodePayload(node=a)),
                schematic.set_node(schematic.SetNodePayload(node=b)),
                schematic.add_edge(schematic.AddEdgePayload(edge=edge)),
                schematic.set_node_position(
                    schematic.SetNodePositionPayload(key="b", position=moved)
                ),
            ],
        )
        got = client.schematics.retrieve(key=s.key)
        assert got.nodes == [a, b.model_copy(update={"position": moved})]
        assert got.edges == [edge]

    def test_delete(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should delete a schematic."""
        s = client.schematics.create(name="To Delete", project=project.key)
        client.schematics.delete(s.key)
        with pytest.raises(NotFoundError):
            client.schematics.retrieve(key=s.key)

    def test_delete_multiple(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should delete multiple schematics."""
        s1 = client.schematics.create(name="Delete 1", project=project.key)
        s2 = client.schematics.create(name="Delete 2", project=project.key)
        client.schematics.delete([s1.key, s2.key])
        assert client.schematics.retrieve(keys=[s1.key, s2.key]) == []


def _symbol(name: str, g: group.Group | None = None) -> symbol.Symbol:
    return symbol.Symbol(
        name=name,
        data=symbol.Spec(drawing=symbol.SVGDrawing(markup="<svg></svg>")),
        group=g.key if g is not None else None,
    )


@pytest.fixture
def parent_group(client: sy.Synnax) -> group.Group:
    return client.groups.create(f"symbols-{uuid4()}", scope="schematic_symbol")


@pytest.mark.schematic
class TestSymbolClient:
    def test_create(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should create a single symbol."""
        s = client.schematics.symbols.create(_symbol("Test Symbol", parent_group))
        assert s.name == "Test Symbol"
        assert s.data.drawing.markup == "<svg></svg>"

    def test_create_multiple(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should create multiple symbols."""
        symbols = client.schematics.symbols.create(
            [_symbol("Multi 1", parent_group), _symbol("Multi 2", parent_group)]
        )
        assert [s.name for s in symbols] == ["Multi 1", "Multi 2"]

    def test_retrieve_by_key(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should retrieve a symbol by key."""
        created = client.schematics.symbols.create(_symbol("Retrieve Me", parent_group))
        retrieved = client.schematics.symbols.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.name == "Retrieve Me"

    def test_retrieve_by_keys(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should retrieve multiple symbols by keys."""
        s1, s2 = client.schematics.symbols.create(
            [_symbol("Symbol A", parent_group), _symbol("Symbol B", parent_group)]
        )
        retrieved = client.schematics.symbols.retrieve(keys=[s1.key, s2.key])
        assert {s.key for s in retrieved} == {s1.key, s2.key}

    def test_retrieve_by_project(self, client: sy.Synnax) -> None:
        """Should put a symbol in the project of its group and retrieve it by that
        project."""
        project = client.projects.create(name=str(uuid4()))
        valves = client.groups.create(
            "Valves",
            scope="schematic_symbol",
            parent=sy.project.resource_id(project.key),
        )
        created = client.schematics.symbols.create(_symbol("Relief valve", valves))
        assert created.project == project.key
        retrieved = client.schematics.symbols.retrieve(projects=project.key)
        assert [s.key for s in retrieved] == [created.key]

    def test_retrieve_unused(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should retrieve empty uses for a symbol that nothing uses."""
        created = client.schematics.symbols.create(_symbol("Unused", parent_group))
        symbols = client.schematics.symbols
        assert symbols.retrieve(key=created.key, include_uses=True).uses == []
        assert symbols.retrieve(key=created.key).uses is None

    def test_retrieve_uses(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should retrieve the schematics whose symbol nodes draw a symbol."""
        created = client.schematics.symbols.create(_symbol("Used", parent_group))
        project = client.projects.create(name=str(uuid4()))
        s = client.schematics.create(
            sy.Schematic(
                project=project.key,
                name=str(uuid4()),
                nodes=[
                    schematic.Node(
                        key="symbol",
                        position=spatial.XY(x=0, y=0),
                        config=schematic.SymbolNodeConfig(
                            spec=symbol.CustomRef(key=created.key)
                        ),
                    )
                ],
            )
        )
        res = client.schematics.symbols.retrieve(keys=[created.key], include_uses=True)
        assert [r.uses for r in res] == [[schematic.resource_id(s.key)]]

    def test_retrieve_where(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should keep the symbols that match the where and the other filters."""
        a, b = client.schematics.symbols.create(
            [_symbol("A", parent_group), _symbol("B", parent_group)]
        )
        where = symbol.Where(not_=symbol.Where(key=sy.filter.Set[symbol.Key](eq=a.key)))
        res = client.schematics.symbols.retrieve(
            where=where, keys=[a.key, b.key, uuid4()]
        )
        assert [r.key for r in res] == [b.key]

    def test_retrieve_by_group(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should keep the symbols in the given groups, or the symbols in no group."""
        a, b = client.schematics.symbols.create(
            [_symbol("In group", parent_group), _symbol("No group")]
        )
        res = client.schematics.symbols.retrieve(groups=parent_group.key)
        assert [r.key for r in res] == [a.key]
        ungrouped = client.schematics.symbols.retrieve(
            key=[a.key, b.key], grouped=False
        )
        assert [r.key for r in ungrouped] == [b.key]

    def test_retrieve_with_search_term(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should search for symbols by name."""
        prefix = f"searchable-symbol-{uuid4()}"
        client.schematics.symbols.create(
            [_symbol(f"{prefix}-1", parent_group), _symbol(f"{prefix}-2", parent_group)]
        )

        def check() -> None:
            results = client.schematics.symbols.retrieve(search_term=prefix)
            assert len(results) >= 2
            assert all(prefix in s.name for s in results)

        assert_eventually(check)

    def test_retrieve_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when the key does not exist."""
        with pytest.raises(NotFoundError):
            client.schematics.symbols.retrieve(key=uuid4())

    def test_retrieve_key_list(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should return a list for a list of keys, even with one key."""
        a = client.schematics.symbols.create(_symbol("A", parent_group))
        res = client.schematics.symbols.retrieve(key=[a.key])
        assert [r.key for r in res] == [a.key]

    def test_retrieve_plain_key_beside_fields(
        self, client: sy.Synnax, parent_group: group.Group
    ) -> None:
        """Should return one symbol for a plain key beside other fields."""
        symbols = client.schematics.symbols
        a = symbols.create(_symbol("A", parent_group))
        assert symbols.retrieve(key=a.key, not_={"key": uuid4()}).key == a.key
        with pytest.raises(NotFoundError, match=r"Found no symbol where .+"):
            symbols.retrieve(key=a.key, not_={"key": a.key})

    def test_retrieve_or(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should retrieve the symbols that match any filter in or_."""
        a = client.schematics.symbols.create(_symbol("A", parent_group))
        b = client.schematics.symbols.create(_symbol("B", parent_group))
        res = client.schematics.symbols.retrieve(or_=[{"key": a.key}, {"key": [b.key]}])
        assert {r.key for r in res} == {a.key, b.key}

    def test_rename(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should rename a symbol."""
        s = client.schematics.symbols.create(_symbol("Before Rename", parent_group))
        client.schematics.symbols.rename(s.key, "After Rename")
        assert client.schematics.symbols.retrieve(key=s.key).name == "After Rename"

    def test_dispatch(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should apply actions to a symbol."""
        s = client.schematics.symbols.create(_symbol("Before", parent_group))
        markup = "<svg><circle r='1'/></svg>"
        client.schematics.symbols.dispatch(
            s.key,
            [
                symbol.set(symbol.SetPayload(path=["name"], value="After")),
                symbol.set(
                    symbol.SetPayload(path=["data", "drawing", "markup"], value=markup)
                ),
            ],
        )
        got = client.schematics.symbols.retrieve(key=s.key)
        assert got.name == "After"
        assert got.data.drawing == symbol.SVGDrawing(markup=markup)

    def test_delete(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should delete symbols."""
        s1, s2 = client.schematics.symbols.create(
            [_symbol("Delete 1", parent_group), _symbol("Delete 2", parent_group)]
        )
        client.schematics.symbols.delete([s1.key, s2.key])
        with pytest.raises(NotFoundError):
            client.schematics.symbols.retrieve(key=s1.key)

    def test_delete_group(self, client: sy.Synnax, parent_group: group.Group) -> None:
        """Should delete a group and every symbol in it."""
        s = client.schematics.symbols.create(_symbol("In Group", parent_group))
        client.schematics.symbols.delete_group(parent_group.key)
        with pytest.raises(NotFoundError):
            client.schematics.symbols.retrieve(key=s.key)
        with pytest.raises(NotFoundError):
            client.groups.retrieve(parent_group.key)

    def test_export_import_group(
        self, client: sy.Synnax, parent_group: group.Group, tmp_path: Path
    ) -> None:
        """Should import an exported group bundle back as a new group."""
        client.schematics.symbols.create(_symbol("Inlet", parent_group))
        bundle = tmp_path / "symbols.zip"
        client.schematics.symbols.export_group(parent_group.key, bundle)
        with zipfile.ZipFile(bundle) as archive:
            assert "manifest.json" in archive.namelist()
        imported = client.schematics.symbols.import_group(bundle)
        assert imported.key != parent_group.key
        assert imported.name == f"{parent_group.name} (1)"
        symbols = client.schematics.symbols.retrieve(groups=imported.key)
        assert [s.name for s in symbols] == ["Inlet"]

    def test_export_missing_group(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should raise NotFoundError when the group does not exist."""
        dest = tmp_path / "missing.zip"
        with pytest.raises(NotFoundError):
            client.schematics.symbols.export_group(uuid4(), dest)
        assert not dest.exists()

    def test_import_group_too_large(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should report both byte counts when the client refuses a bundle."""
        path = tmp_path / "large.zip"
        path.write_bytes(bytes(freighter.REQUEST_SIZE_LIMIT + 1))
        message = "the file has 4,194,305 bytes, and an import takes at most 4,194,304"
        with pytest.raises(sy.TooLargeError, match=message):
            client.schematics.symbols.import_group(path)

    def test_import_group_not_symbols(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should raise ValidationError when the bundle has no manifest."""
        bundle = tmp_path / "empty.zip"
        with zipfile.ZipFile(bundle, "w") as archive:
            archive.writestr("notes.txt", "not symbols")
        with pytest.raises(sy.ValidationError, match=r"bundle holds no manifest\.json"):
            client.schematics.symbols.import_group(bundle)

    def test_retrieve_builtins(self, client: sy.Synnax) -> None:
        """Should retrieve the symbols that the Core ships."""
        builtins = {b.name: b for b in client.schematics.symbols.retrieve_builtins()}
        assert len(builtins) == 370
        valve = builtins["valve"]
        assert [s.key for s in valve.states] == ["active"]
        assert [(c.key, c.name) for c in valve.commands] == [
            ("deactivate", "Close"),
            ("activate", "Open"),
        ]
        assert len(builtins["light"].states) == 1
        assert builtins["light"].commands == []
