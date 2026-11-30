#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from pydantic import ValidationError

import synnax as sy
from x import filter


class TestModbusServerWhere:
    def test_parses_aliased_children(self) -> None:
        """Should parse and, or, and not children by their wire names."""
        where = sy.modbus.server.Where.model_validate(
            {
                "and": [{"name": {"contains": "PLC"}}],
                "or": [{"rack": {"eq": 1}}],
                "not": {"name": {"eq": "spare"}},
            }
        )
        assert where.and_ is not None
        assert where.and_[0].name == filter.String(contains="PLC")
        assert where.not_ is not None
        dumped = where.model_dump(by_alias=True, exclude_none=True)
        assert set(dumped) == {"and", "or", "not"}

    def test_rejects_an_unknown_field(self) -> None:
        """Should reject a where on a field the filter does not have."""
        with pytest.raises(ValidationError):
            sy.modbus.server.Where.model_validate({"reads": {"eq": []}})


class TestModbusServerRetrieveRequest:
    def test_defaults(self) -> None:
        """Should default to no filter, no search term, and no statuses."""
        req = sy.modbus.server.RetrieveRequest()
        assert req.where is None
        assert req.search_term == ""
        assert req.include_status is False

    def test_rejects_an_unknown_field(self) -> None:
        """Should reject a field the request does not have."""
        with pytest.raises(ValidationError):
            sy.modbus.server.RetrieveRequest.model_validate({"order": "name"})
