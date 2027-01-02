#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pydantic
import pytest

import synnax as sy
from x import filter
from x.testutil import assert_eventually, untyped
from x.uuid import NIL


def text_of(arc: sy.arc.Arc) -> sy.Text:
    assert isinstance(arc.source, sy.arc.TextSource)
    return arc.source.text


def graph_of(arc: sy.arc.Arc) -> sy.Graph:
    assert isinstance(arc.source, sy.arc.GraphSource)
    return arc.source.graph


def create_arc_task(client: sy.Synnax, task: sy.arc.Task) -> sy.Task:
    """Creates task on the cluster from its payload."""
    return client.tasks.create(
        name=task.name, type="arc", config=task.to_payload().config
    )


@pytest.mark.arc
class TestArc:
    """Tests for Arc CRUD operations."""

    def test_create_from_kwargs(self, client: sy.Synnax) -> None:
        """Should create an Arc from keyword arguments."""
        name = f"test-arc-{uuid4()}"
        arc = client.arcs.create(
            name=name,
            mode="text",
            text=sy.Text(raw="x := 1"),
        )
        assert arc.name == name
        assert arc.key != NIL
        assert arc.source.mode == "text"
        assert text_of(arc).raw == "x := 1"

    def test_create_from_instance(self, client: sy.Synnax) -> None:
        """Should create an Arc from an existing instance."""
        name = f"test-arc-{uuid4()}"
        arc = sy.arc.Automation(
            name=name, source=sy.arc.TextSource(text=sy.Text(raw="y := 2"))
        )
        created = client.arcs.create(arc)
        assert created.name == name
        assert created.key != NIL
        assert text_of(created).raw == "y := 2"

    def test_create_rejects_the_body_of_the_other_mode(self, client: sy.Synnax) -> None:
        """Should reject a graph for a text Arc and text for a graph Arc."""
        with pytest.raises(ValueError, match="takes no graph"):
            client.arcs.create(name=f"test-arc-{uuid4()}", graph=sy.Graph())
        with pytest.raises(ValueError, match="takes no text"):
            client.arcs.create(
                name=f"test-arc-{uuid4()}", mode="graph", text=sy.Text(raw="x := 1")
            )

    def test_create_module(self, client: sy.Synnax) -> None:
        """Should create a module and read its type back."""
        name = f"test_module_{uuid4().hex}"
        created = client.arcs.create(name=name, mode="text", type="module")
        assert isinstance(created, sy.arc.Module)
        assert isinstance(client.arcs.retrieve(key=created.key), sy.arc.Module)

    def test_create_multiple(self, client: sy.Synnax) -> None:
        """Should create multiple Arcs at once."""
        arcs = [
            sy.arc.Automation(name=f"test-arc-multi-{uuid4()}"),
            sy.arc.Automation(name=f"test-arc-multi-{uuid4()}"),
        ]
        created = client.arcs.create(arcs)
        assert len(created) == 2
        for arc in created:
            assert arc.name.startswith("test-arc-multi-")
            assert arc.key != NIL

    def test_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should retrieve an Arc by key."""
        name = f"test-arc-{uuid4()}"
        created = client.arcs.create(name=name, mode="text")
        retrieved = client.arcs.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.name == name

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should retrieve an Arc by name."""
        name = f"test-arc-{uuid4()}"
        created = client.arcs.create(name=name, mode="text")
        retrieved = client.arcs.retrieve(name=name)
        assert retrieved.key == created.key
        assert retrieved.name == name

    def test_retrieve_multiple_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve multiple Arcs by keys."""
        arcs = [
            sy.arc.Automation(name=f"test-arc-keys-{uuid4()}"),
            sy.arc.Automation(name=f"test-arc-keys-{uuid4()}"),
        ]
        created = client.arcs.create(arcs)
        keys = [arc.key for arc in created]
        retrieved = client.arcs.retrieve(keys=keys)
        assert len(retrieved) == 2
        retrieved_keys = {arc.key for arc in retrieved}
        assert retrieved_keys == set(keys)

    def test_retrieve_where(self, client: sy.Synnax) -> None:
        """Should keep Arcs that match a filter tree and the given keys."""
        prefix = f"test-arc-where-{uuid4()}"
        created = client.arcs.create(
            [
                sy.arc.Automation(name=f"{prefix}-a"),
                sy.arc.Automation(name=f"{prefix}-b"),
            ]
        )
        keys = [arc.key for arc in created]
        where = sy.arc.Where(name=filter.String(regex=f"^{prefix}-b$"))
        retrieved = client.arcs.retrieve(where=where, keys=keys)
        assert [arc.key for arc in retrieved] == [created[1].key]

    def test_retrieve_by_folder(self, client: sy.Synnax) -> None:
        """Should keep no Arcs for a folder that holds none."""
        created = client.arcs.create(name=f"test-arc-{uuid4()}", mode="text")
        assert client.arcs.retrieve(key=[created.key], folders=uuid4()) == []

    def test_retrieve_by_projects(self, client: sy.Synnax) -> None:
        """Should create one name in two projects and return the Arc of one project."""
        name = f"arc_{uuid4().hex}"
        first, second = (client.projects.create(name=str(uuid4())) for _ in range(2))
        arcs = [client.arcs.create(name=name, project=p.key) for p in (first, second)]
        assert [a.project for a in arcs] == [first.key, second.key]
        res = client.arcs.retrieve(name=[name], projects=second.key)
        assert [a.key for a in res] == [arcs[1].key]

    def test_retrieve_name_operator(self, client: sy.Synnax) -> None:
        """Should retrieve the Arcs whose name matches an operator."""
        prefix = f"test-arc-op-{uuid4()}"
        created = client.arcs.create(
            [
                sy.arc.Automation(name=f"{prefix}-a"),
                sy.arc.Automation(name=f"{prefix}-b"),
            ]
        )
        retrieved = client.arcs.retrieve(name={"starts_with": prefix})
        assert {arc.key for arc in retrieved} == {arc.key for arc in created}

    def test_retrieve_plain_key_beside_fields(self, client: sy.Synnax) -> None:
        """Should return one Arc for a plain key beside other fields."""
        name = f"test-arc-{uuid4()}"
        created = client.arcs.create(name=name, mode="text")
        found = client.arcs.retrieve(key=created.key, name={"in": [name]})
        assert found.key == created.key
        with pytest.raises(sy.NotFoundError):
            client.arcs.retrieve(key=created.key, name="other")

    def test_retrieve_one(self, client: sy.Synnax) -> None:
        """Should return one Arc for any filter when one is set."""
        name = f"test-arc-{uuid4()}"
        created = client.arcs.create(name=name, mode="text")
        found = client.arcs.retrieve(name={"starts_with": name}, one=True)
        assert found.key == created.key

    def test_retrieve_none_field(self, client: sy.Synnax) -> None:
        """Should reject a field set to None, since it would select every Arc."""
        with pytest.raises(sy.ValidationError, match="key is None"):
            untyped(client.arcs.retrieve)(key=None)

    def test_retrieve_compiled(self, client: sy.Synnax) -> None:
        """Should return the compiled program when include_program is True."""
        created = client.arcs.create(
            name=f"test-arc-{uuid4()}",
            mode="text",
            text=sy.Text(raw="func f() {}"),
        )
        retrieved = client.arcs.retrieve(key=created.key, include_program=True)
        assert isinstance(retrieved, sy.arc.Automation)
        assert retrieved.program is not None
        assert retrieved.program.wasm.startswith(b"\x00asm")

    def test_retrieve_module_status(self, client: sy.Synnax) -> None:
        """Should return a module's compile status when include_status is True."""
        created = client.arcs.create(
            name=f"test_module_{uuid4().hex}",
            type="module",
            mode="text",
            text=sy.Text(raw="export func f() i64 { return 1 }"),
        )
        assert isinstance(client.arcs.retrieve(key=created.key), sy.arc.Module)

        def compiled() -> None:
            retrieved = client.arcs.retrieve(key=created.key, include_status=True)
            assert isinstance(retrieved, sy.arc.Module)
            assert retrieved.status is not None
            assert retrieved.status.message == "Compiled"

        assert_eventually(compiled)

    def test_retrieve_changes(self, client: sy.Synnax) -> None:
        """Should name an imported module that changed after the deploy."""
        path = f"test_changes_{uuid4().hex}"
        module = client.arcs.create(
            name=path,
            type="module",
            mode="text",
            text=sy.Text(raw="export func g() i64 { return 1 }"),
        )
        created = client.arcs.create(
            name=f"test_changes_{uuid4().hex}",
            mode="text",
            text=sy.Text(raw=f"import {path}\n\nfunc f() i64 {{ return {path}.g() }}"),
        )
        assert isinstance(created, sy.arc.Automation)
        rack = client.racks.create(name=f"test_changes_{uuid4().hex}")
        tsk = client.arcs.update_task(created.key, rack=rack.key)
        assert tsk is not None
        retrieved = client.arcs.retrieve(key=created.key, include_changes=True)
        assert isinstance(retrieved, sy.arc.Automation)
        assert retrieved.changes == []
        client.statuses.set(
            sy.task.Status(
                variant=sy.status.VARIANT_SUCCESS,
                message="Task running",
                details=sy.task.StatusDetails(
                    running=True, config_hash=tsk.config_hash
                ),
                owner=tsk.resource_id,
            )
        )
        client.arcs.set_text(module.key, "export func g() i64 { return 2 }")

        def changed() -> None:
            retrieved = client.arcs.retrieve(key=created.key, include_changes=True)
            assert isinstance(retrieved, sy.arc.Automation)
            assert retrieved.changes == [
                sy.arc.Change(type="module", path=path, kind="changed")
            ]

        assert_eventually(changed)

    def test_retrieve_not_compiled(self, client: sy.Synnax) -> None:
        """Should return no program when include_program is not set."""
        created = client.arcs.create(
            name=f"test-arc-{uuid4()}",
            mode="text",
            text=sy.Text(raw="func f() {}"),
        )
        retrieved = client.arcs.retrieve(key=created.key)
        assert isinstance(retrieved, sy.arc.Automation)
        assert retrieved.program is None

    def test_retrieve_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when Arc is not found."""
        with pytest.raises(sy.NotFoundError):
            client.arcs.retrieve(name=f"nonexistent-arc-{uuid4()}")

    def test_set_text(self, client: sy.Synnax) -> None:
        """Should replace the text of an Arc on each call."""
        arc = client.arcs.create(
            name=f"test-arc-{uuid4()}", mode="text", text=sy.Text(raw="x := 1")
        )
        client.arcs.set_text(arc.key, "y := 2")
        assert text_of(client.arcs.retrieve(key=arc.key)).raw == "y := 2"
        client.arcs.set_text(arc.key, "z := 3 // é")
        assert text_of(client.arcs.retrieve(key=arc.key)).raw == "z := 3 // é"

    def test_set_text_of_a_graph(self, client: sy.Synnax) -> None:
        """Should refuse to set the text of a graph-mode Arc."""
        arc = client.arcs.create(name=f"test-arc-{uuid4()}", mode="graph")
        with pytest.raises(ValueError, match="graph-mode Arc and has no text"):
            client.arcs.set_text(arc.key, "x := 1")

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename an Arc and keep its text."""
        arc = client.arcs.create(
            name=f"test-arc-{uuid4()}", mode="text", text=sy.Text(raw="x := 1")
        )
        name = f"test-arc-{uuid4()}"
        client.arcs.rename(arc.key, name)
        got = client.arcs.retrieve(key=arc.key)
        assert got.name == name
        assert text_of(got).raw == "x := 1"

    def test_rename_module(self, client: sy.Synnax) -> None:
        """Should move the handle of a renamed module, and each import of it."""
        suffix = uuid4().hex
        module = client.arcs.create(name=f"mod_{suffix}", type="module")
        importer = client.arcs.create(
            name=f"test-arc-{uuid4()}",
            mode="text",
            text=sy.Text(raw=f"import mod_{suffix}"),
        )
        name = f"Pump start {suffix}"
        client.arcs.rename(module.key, name)
        got = client.arcs.retrieve(handle=f"pump_start_{suffix}")
        assert got.key == module.key
        assert got.name == name
        assert (
            text_of(client.arcs.retrieve(key=importer.key)).raw
            == f"import pump_start_{suffix} as mod_{suffix}"
        )

    def test_create_with_handle(self, client: sy.Synnax) -> None:
        """Should create an Arc with a handle and refuse it for a second Arc."""
        handle = f"Pump_{uuid4().hex}"
        arc = client.arcs.create(name=f"test-arc-{uuid4()}", handle=handle)
        assert arc.handle == handle
        assert client.arcs.retrieve(handle=[handle]) == [arc]
        with pytest.raises(sy.ValidationError, match=f'handle "{handle}" is already'):
            client.arcs.create(name=f"test-arc-{uuid4()}", handle=handle.lower())

    def test_rename_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no Arc has the key."""
        with pytest.raises(sy.NotFoundError):
            client.arcs.rename(uuid4(), "missing")

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply several actions to the graph of an Arc."""
        arc = client.arcs.create(name=f"test-arc-{uuid4()}", mode="graph")
        source = sy.arc.GraphNode(key="source", position=sy.arc.Position(x=0, y=0))
        sink = sy.arc.GraphNode(key="sink", position=sy.arc.Position(x=100, y=0))
        edge = sy.arc.GraphEdge(
            key="edge",
            source=sy.arc.Handle(node="source", param="output"),
            target=sy.arc.Handle(node="sink", param="input"),
            kind=sy.arc.ir.EdgeKind.continuous,
        )
        moved = sy.arc.Position(x=200, y=50)
        client.arcs.dispatch(
            arc.key,
            [
                sy.arc.set_node(sy.arc.SetNodePayload(node=source)),
                sy.arc.set_node(sy.arc.SetNodePayload(node=sink)),
                sy.arc.add_edge(sy.arc.AddEdgePayload(edge=edge)),
                sy.arc.set_node_position(
                    sy.arc.SetNodePositionPayload(key="sink", position=moved)
                ),
            ],
        )
        graph = graph_of(client.arcs.retrieve(key=arc.key))
        assert {n.key: n.position for n in graph.nodes} == {
            "source": source.position,
            "sink": moved,
        }
        assert [e.key for e in graph.edges] == ["edge"]

    def test_delete_single(self, client: sy.Synnax) -> None:
        """Should delete a single Arc."""
        name = f"test-arc-delete-{uuid4()}"
        arc = client.arcs.create(name=name, mode="text")
        client.arcs.delete(arc.key)
        with pytest.raises(sy.NotFoundError):
            client.arcs.retrieve(key=arc.key)

    def test_delete_multiple(self, client: sy.Synnax) -> None:
        """Should delete multiple Arcs."""
        arcs = [
            sy.arc.Automation(name=f"test-arc-delete-multi-{uuid4()}"),
            sy.arc.Automation(name=f"test-arc-delete-multi-{uuid4()}"),
        ]
        created = client.arcs.create(arcs)
        keys = [arc.key for arc in created]
        client.arcs.delete(keys)
        for key in keys:
            with pytest.raises(sy.NotFoundError):
                client.arcs.retrieve(key=key)

    def test_search(self, client: sy.Synnax) -> None:
        """Should search for Arcs by name."""
        unique_prefix = f"searchable-arc-{uuid4()}"
        client.arcs.create(
            [
                sy.arc.Automation(name=f"{unique_prefix}-1"),
                sy.arc.Automation(name=f"{unique_prefix}-2"),
            ]
        )

        def check() -> None:
            results = client.arcs.retrieve(search_term=unique_prefix)
            assert len(results) >= 2
            for arc in results:
                assert unique_prefix in arc.name

        assert_eventually(check)


@pytest.mark.arc
class TestArcGraph:
    """Tests for Arc graph mode functionality."""

    def test_graph_with_edges(self, client: sy.Synnax) -> None:
        """Should create an Arc with graph nodes and edges."""
        name = f"test-arc-graph-{uuid4()}"
        graph = sy.Graph(
            nodes=[
                sy.GraphNode(key="node1", position=sy.Position(x=0, y=0)),
                sy.GraphNode(key="node2", position=sy.Position(x=100, y=0)),
            ],
            edges=[
                sy.GraphEdge(
                    key="edge1",
                    source=sy.Handle(param="output", node="node1"),
                    target=sy.Handle(param="input1", node="node2"),
                    kind=sy.arc.ir.EdgeKind.continuous,
                ),
            ],
            inputs={
                "node1": {"type": "constant", "value": 1},
                "node2": {"type": "add"},
            },
        )
        arc = client.arcs.create(name=name, mode="graph", graph=graph)
        assert arc.source.mode == "graph"
        assert len(graph_of(arc).nodes) == 2
        assert len(graph_of(arc).edges) == 1
        assert graph_of(arc).nodes[0].key == "node1"
        assert graph_of(arc).edges[0].source.node == "node1"
        assert graph_of(arc).edges[0].target.node == "node2"


@pytest.mark.arc
class TestArcTask:
    """Tests for Arc task functionality."""

    def test_create_arc_task(self, client: sy.Synnax) -> None:
        """Should create an Arc task."""
        arc = client.arcs.create(
            name=f"test-arc-task-{uuid4()}",
            mode="text",
            text=sy.Text(raw="x := 1"),
        )
        task = sy.arc.Task(
            name=f"Test Arc Task {uuid4()}", arc_key=arc.key, auto_start=False
        )
        assert task.config.arc_key == arc.key
        assert task.config.auto_start is False
        assert task.TYPE == "arc"

    def test_arc_task_to_payload(self, client: sy.Synnax) -> None:
        """Should convert Arc task to payload."""
        arc = client.arcs.create(
            name=f"test-arc-task-{uuid4()}",
            mode="text",
        )
        task = sy.arc.Task(name="Test Arc Task", arc_key=arc.key)
        payload = task.to_payload()
        assert payload.type == "arc"
        assert payload.name == "Test Arc Task"
        assert payload.config["arc_key"] == str(arc.key)

    def test_arc_task_keeps_stored_fields(self) -> None:
        """Should keep the hash and data saving flag of a stored config."""
        stored = {
            "arc_key": str(uuid4()),
            "hash": "abc",
            "data_saving_disabled": True,
        }
        task = sy.arc.Task(
            internal=sy.task.Task(name="Test Task", type="arc", config=stored)
        )
        config = task.to_payload().config
        assert config["hash"] == "abc"
        assert config["data_saving_disabled"] is True

    def test_arc_task_requires_arc_key(self) -> None:
        """Should raise error when arc_key is not provided."""
        with pytest.raises(ValueError, match="arc_key is required"):
            sy.arc.Task(name="Test")

    def test_create_arc_task_on_cluster(self, client: sy.Synnax) -> None:
        """Should create an Arc task on the cluster."""
        arc = client.arcs.create(
            name=f"test-arc-task-cluster-{uuid4()}",
            mode="text",
            text=sy.Text(raw="x := 1"),
        )
        task_name = f"Test Arc Task {uuid4()}"
        task = sy.arc.Task(name=task_name, arc_key=arc.key, auto_start=False)
        created = create_arc_task(client, task)
        assert created.key is not None
        assert created.name == task_name
        assert created.type == "arc"
        assert created.config["arc_key"] == str(arc.key)

    def test_retrieve_arc_task(self, client: sy.Synnax) -> None:
        """Should retrieve an Arc task from the cluster."""
        arc = client.arcs.create(name=f"test-arc-task-retrieve-{uuid4()}", mode="text")
        task = sy.arc.Task(name=f"Test Arc Task {uuid4()}", arc_key=arc.key)
        created = create_arc_task(client, task)
        retrieved = client.tasks.retrieve(key=created.key)
        assert retrieved.key == created.key
        assert retrieved.type == "arc"

    def test_retrieve_tasks_by_arc(self, client: sy.Synnax) -> None:
        """Should retrieve only the tasks that run the given Arcs."""
        arcs = [
            client.arcs.create(name=f"test-arc-by-arc-{uuid4()}", mode="text")
            for _ in range(2)
        ]
        created = [
            create_arc_task(
                client, sy.arc.Task(name=f"Test Arc Task {uuid4()}", arc_key=a.key)
            )
            for a in arcs
        ]
        retrieved = client.tasks.retrieve(arcs=[arcs[0].key])
        assert [t.key for t in retrieved] == [created[0].key]

    def test_wrap_retrieved_task_as_arc_task(self, client: sy.Synnax) -> None:
        """Should wrap a retrieved task as an ArcTask."""
        arc = client.arcs.create(name=f"test-arc-task-wrap-{uuid4()}", mode="text")
        task = sy.arc.Task(name=f"Test Arc Task {uuid4()}", arc_key=arc.key)
        created = create_arc_task(client, task)
        retrieved = client.tasks.retrieve(key=created.key)
        arc_task = sy.arc.Task(internal=retrieved)
        assert arc_task.config.arc_key == arc.key
        assert arc_task.config.auto_start is False

    def test_update_task_binds_to_rack(self, client: sy.Synnax) -> None:
        """Should create the automation's task on the rack with its compiled hash."""
        arc = client.arcs.create(
            name=f"test-arc-bind-{uuid4()}", mode="text", text=sy.Text(raw="x := 1")
        )
        rack = client.racks.create(name=f"test-arc-bind-{uuid4()}")
        task = client.arcs.update_task(arc.key, rack=rack.key)
        assert task is not None
        assert task.rack == rack.key
        config = sy.arc.Task(internal=task).config
        assert config.arc_key == arc.key
        assert config.hash != ""

    def test_update_task_unbinds(self, client: sy.Synnax) -> None:
        """Should delete the task and return None for an unbind."""
        arc = client.arcs.create(name=f"test-arc-unbind-{uuid4()}", mode="text")
        rack = client.racks.create(name=f"test-arc-unbind-{uuid4()}")
        task = client.arcs.update_task(arc.key, rack=rack.key)
        assert task is not None
        assert client.arcs.update_task(arc.key, unbind=True) is None
        with pytest.raises(sy.NotFoundError):
            client.tasks.retrieve(key=task.key)

    def test_update_task_uses_units(self, client: sy.Synnax) -> None:
        """Should make an automation from before a unit read its channel in the unit."""
        pressure = client.channels.create(
            name=f"p_{uuid4().hex}", data_type=sy.DataType.FLOAT32, virtual=True
        )
        high = client.channels.create(
            name=f"high_{uuid4().hex}", data_type=sy.DataType.BOOLEAN, virtual=True
        )
        arc = client.arcs.create(
            name=f"test-arc-units-{uuid4()}",
            mode="text",
            text=sy.Text(raw=f"{pressure.name} > 50psi -> {high.name}"),
        )
        rack = client.racks.create(name=f"test-arc-units-{uuid4()}")
        client.arcs.update_task(arc.key, rack=rack.key)
        client.channels.dispatch(
            pressure.key,
            [sy.channel.label_unit(sy.channel.LabelUnitPayload(key=0, unit="bar"))],
        )
        assert len(client.arcs.retrieve(key=arc.key).units) == 1
        changes = client.arcs.retrieve_affected_programs(arc=arc.key)
        assert changes.hidden == 0
        assert [(e.name, e.changes) for e in changes.programs] == [
            (
                arc.name,
                [sy.channel.ProgramChange(line=1, message="50psi is 3.44738 bar")],
            )
        ]
        client.arcs.update_task(arc.key, use_units=True)
        assert client.arcs.retrieve(key=arc.key).units == []

    def test_follow_unit(self, client: sy.Synnax) -> None:
        """Should take the numbers of an automation to be in the new unit."""
        pressure = client.channels.create(
            name=f"p_{uuid4().hex}",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            unit="psi",
        )
        high = client.channels.create(
            name=f"high_{uuid4().hex}", data_type=sy.DataType.BOOLEAN, virtual=True
        )
        arc = client.arcs.create(
            name=f"test-arc-follow-{uuid4()}",
            mode="text",
            text=sy.Text(raw=f"{pressure.name} > 50 -> {high.name}"),
        )
        while not client.arcs.retrieve(key=arc.key).reads:
            sy.sleep(0.05)
        client.channels.dispatch(
            pressure.key,
            [sy.channel.set_unit(sy.channel.SetUnitPayload(unit="bar"))],
        )
        assert len(client.arcs.retrieve(key=arc.key).units) == 1
        client.arcs.dispatch(
            arc.key,
            [sy.arc.follow_unit(sy.arc.FollowUnitPayload(channel=pressure.key))],
        )
        assert client.arcs.retrieve(key=arc.key).units == []

    def test_retrieve_affected_programs_of_channel(self, client: sy.Synnax) -> None:
        """Should name the automation whose numbers a corrected label changes."""
        pressure = client.channels.create(
            name=f"p_{uuid4().hex}",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            unit="psi",
        )
        high = client.channels.create(
            name=f"high_{uuid4().hex}", data_type=sy.DataType.BOOLEAN, virtual=True
        )
        arc = client.arcs.create(
            name=f"test-arc-label-{uuid4()}",
            mode="text",
            text=sy.Text(raw=f"{pressure.name} > 60psi -> {high.name}"),
        )
        while not client.arcs.retrieve(key=arc.key).reads:
            sy.sleep(0.05)
        changes = client.arcs.retrieve_affected_programs(
            channel=pressure.key,
            actions=[
                sy.channel.label_unit(sy.channel.LabelUnitPayload(key=0, unit="bar"))
            ],
        )
        assert [e.record.key for e in changes.programs] == [str(arc.key)]
        assert changes.programs[0].changes[0].message == "60psi is 4.13685 bar"
        changes = client.arcs.retrieve_affected_programs(
            channel=pressure.key,
            actions=[sy.channel.set_unit(sy.channel.SetUnitPayload(unit="V"))],
        )
        assert [e.changes[0].message for e in changes.programs] == [
            "skips each new sample, since V does not convert to psi"
        ]
        assert client.channels.retrieve(pressure.key).unit == "psi"

    def test_retrieve_affected_programs_of_data_type(self, client: sy.Synnax) -> None:
        """Should name the automation that an edit or a deploy stops from starting."""
        level, copy = (
            client.channels.create(
                name=f"{name}_{uuid4().hex}", data_type=sy.DataType.INT16, virtual=True
            )
            for name in ("level", "copy")
        )
        client.channels.dispatch(
            level.key, [sy.channel.set_unit(sy.channel.SetUnitPayload(unit="psi"))]
        )
        arc = client.arcs.create(
            name=f"test-arc-copy-{uuid4()}",
            mode="text",
            text=sy.Text(raw=f"{level.name} -> {copy.name}"),
        )
        while not client.arcs.retrieve(key=arc.key).reads:
            sy.sleep(0.05)
        rack = client.racks.create(name=f"test-arc-copy-{uuid4()}")
        device = client.labjack.devices.create(
            sy.labjack.device.Device(
                rack=rack.key,
                name=f"T7 {uuid4()}",
                serial=uuid4().int % (2**32 - 1) + 1,
                connection=sy.labjack.device.CONNECTION_USB,
                model=sy.labjack.device.MODEL_T7,
            )
        )
        task = client.tasks.create(
            name=f"test-arc-copy-{uuid4()}",
            type="labjack_read",
            rack=rack.key,
            config={
                "device": str(device.key),
                "channels": [
                    {
                        "key": "a",
                        "type": "analog",
                        "port": "AIN0",
                        "range": 10,
                        "channel": level.key,
                    }
                ],
            },
        )
        edit = sy.channel.set(
            sy.channel.SetPayload(path=["data_type"], value=sy.DataType.FLOAT64)
        )
        for programs, refused, moves in (
            (
                client.arcs.retrieve_affected_programs(
                    channel=level.key, actions=[edit]
                ),
                [True],
                [],
            ),
            # The new unit skips samples, and the new type stops the next start.
            (
                client.arcs.retrieve_affected_programs(tasks=[task.key]),
                [False, True],
                [(level.key, "psi", "V")],
            ),
        ):
            assert [p.record.key for p in programs.programs] == [str(arc.key)]
            assert [c.refused for c in programs.programs[0].changes] == refused
            assert [(m.channel, m.old, m.new) for m in programs.unit_moves] == moves
        corrected = client.arcs.retrieve_affected_programs(
            tasks=[task.key], correct_units=True
        )
        assert corrected.unit_moves == []
        assert client.channels.retrieve(level.key).data_type == sy.DataType.INT16

    def test_retrieve_affected_programs_of_missing_arc(self, client: sy.Synnax) -> None:
        """Should raise when the Arc does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.arcs.retrieve_affected_programs(arc=uuid4())

    def test_update_task_sets_auto_start(self, client: sy.Synnax) -> None:
        """Should turn on auto start and keep the performance level."""
        arc = client.arcs.create(name=f"test-arc-auto-start-{uuid4()}", mode="text")
        rack = client.racks.create(name=f"test-arc-auto-start-{uuid4()}")
        first = client.arcs.update_task(arc.key, rack=rack.key, performance="high")
        assert first is not None
        assert sy.arc.Task(internal=first).config.auto_start is False
        task = client.arcs.update_task(arc.key, auto_start=True)
        assert task is not None
        assert task.key == first.key
        config = sy.arc.Task(internal=task).config
        assert config.auto_start is True
        assert config.performance == "high"

    def test_update_task_rejects_rack_zero(self, client: sy.Synnax) -> None:
        """Should refuse a rack of 0 before it sends the request."""
        arc = client.arcs.create(name=f"test-arc-rack-0-{uuid4()}", mode="text")
        with pytest.raises(pydantic.ValidationError):
            client.arcs.update_task(arc.key, rack=0)

    def test_update_task_rejects_unbind_with_rack(self, client: sy.Synnax) -> None:
        """Should raise ValidationError when unbinding and setting a rack."""
        arc = client.arcs.create(name=f"test-arc-unbind-rack-{uuid4()}", mode="text")
        rack = client.racks.create(name=f"test-arc-unbind-rack-{uuid4()}")
        with pytest.raises(sy.ValidationError, match="must be empty when unbinding"):
            client.arcs.update_task(arc.key, rack=rack.key, unbind=True)

    def test_update_task_rejects_module(self, client: sy.Synnax) -> None:
        """Should raise ValidationError when binding a module to a rack."""
        module = client.arcs.create(
            name=f"test_arc_bind_module_{uuid4().hex}", type="module", mode="text"
        )
        rack = client.racks.create(name=f"test-arc-bind-{uuid4()}")
        with pytest.raises(
            sy.ValidationError, match="a module cannot be bound to a rack"
        ):
            client.arcs.update_task(module.key, rack=rack.key)

    def test_performance_defaults_to_auto(self) -> None:
        """Should default the performance level to auto."""
        task = sy.arc.Task(name="Test", arc_key=uuid4())
        assert task.to_payload().config["performance"] == "auto"

    def test_keep_performance_through_retrieve(self, client: sy.Synnax) -> None:
        """Should keep the performance level when a retrieved task is saved."""
        arc = client.arcs.create(name=f"test-arc-task-perf-{uuid4()}", mode="text")
        task = sy.arc.Task(
            name=f"Test Arc Task {uuid4()}", arc_key=arc.key, performance="high"
        )
        created = create_arc_task(client, task)
        retrieved = sy.arc.Task(internal=client.tasks.retrieve(key=created.key))
        assert retrieved.config.performance == "high"
        assert retrieved.to_payload().config["performance"] == "high"
