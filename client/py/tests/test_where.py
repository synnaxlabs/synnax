#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass
from types import ModuleType
from typing import Any

import pytest
from pydantic import ValidationError

import synnax as sy
from x import filter


@dataclass
class _Resource:
    """The filter of one resource and the values that exercise it."""

    module: ModuleType
    """The package that holds the Where and RetrieveRequest of the resource."""
    and_field: str
    """A field of the where to filter on in the and children."""
    and_value: filter.String
    """The filter on and_field."""
    unknown_where: dict[str, Any]
    """A where on a field the filter does not have."""
    unknown_request: dict[str, Any]
    """A request with a field the request does not have."""


_RESOURCES = [
    pytest.param(
        _Resource(
            module=sy.ethercat.master,
            and_field="interface",
            and_value=filter.String(eq="eth0"),
            unknown_where={"slaves": {"eq": []}},
            unknown_request={"order": "name"},
        ),
        id="ethercat_master",
    ),
    pytest.param(
        _Resource(
            module=sy.ethercat.slave,
            and_field="name",
            and_value=filter.String(eq="EL3102"),
            unknown_where={"identifier": {"eq": "inlet"}},
            unknown_request={"order": "name"},
        ),
        id="ethercat_slave",
    ),
    pytest.param(
        _Resource(
            module=sy.kafka.cluster,
            and_field="name",
            and_value=filter.String(eq="Plant"),
            unknown_where={"brokers": {"eq": []}},
            unknown_request={"color": "red"},
        ),
        id="kafka_cluster",
    ),
    pytest.param(
        _Resource(
            module=sy.modbus.server,
            and_field="name",
            and_value=filter.String(contains="PLC"),
            unknown_where={"reads": {"eq": []}},
            unknown_request={"reads": []},
        ),
        id="modbus_server",
    ),
]


@pytest.mark.parametrize("resource", _RESOURCES)
class TestWhere:
    def test_parses_aliased_children(self, resource: _Resource) -> None:
        """Should parse and, or, and not children by their wire names."""
        where = resource.module.Where.model_validate(
            {
                "and": [
                    {
                        resource.and_field: resource.and_value.model_dump(
                            exclude_none=True
                        )
                    }
                ],
                "or": [{"name": {"contains": "Bus"}}],
                "not": {"rack": {"eq": 1}},
            }
        )
        assert where.and_ is not None
        assert getattr(where.and_[0], resource.and_field) == resource.and_value
        assert where.not_ is not None
        dumped = where.model_dump(by_alias=True, exclude_none=True)
        assert set(dumped) == {"and", "or", "not"}

    def test_rejects_an_unknown_field(self, resource: _Resource) -> None:
        """Should reject a where on a field the filter does not have."""
        with pytest.raises(ValidationError):
            resource.module.Where.model_validate(resource.unknown_where)


@pytest.mark.parametrize("resource", _RESOURCES)
class TestRetrieveRequest:
    def test_defaults(self, resource: _Resource) -> None:
        """Should default to no filter, no search term, and no statuses."""
        req = resource.module.RetrieveRequest()
        assert req.where is None
        assert req.search_term == ""
        assert req.include_status is False

    def test_rejects_an_unknown_field(self, resource: _Resource) -> None:
        """Should reject a field the request does not have."""
        with pytest.raises(ValidationError):
            resource.module.RetrieveRequest.model_validate(resource.unknown_request)
