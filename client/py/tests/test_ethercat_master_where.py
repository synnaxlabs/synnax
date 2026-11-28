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
from synnax.ethercat.master.types_gen import RetrieveRequest
from x import filter


class TestEtherCATMasterWhere:
    def test_parses_aliased_children(self) -> None:
        """Should parse and, or, and not children by their wire names."""
        where = sy.ethercat.master.Where.model_validate(
            {
                "and": [{"interface": {"eq": "eth0"}}],
                "or": [{"name": {"contains": "Bus"}}],
                "not": {"rack": {"eq": 1}},
            }
        )
        assert where.and_ is not None
        assert where.and_[0].interface == filter.String(eq="eth0")
        assert where.not_ is not None
        dumped = where.model_dump(by_alias=True, exclude_none=True)
        assert set(dumped) == {"and", "or", "not"}

    def test_rejects_an_unknown_field(self) -> None:
        """Should reject a where on a field the filter does not have."""
        with pytest.raises(ValidationError):
            sy.ethercat.master.Where.model_validate({"slaves": {"eq": []}})


class TestEtherCATMasterRetrieveRequest:
    def test_defaults(self) -> None:
        """Should default to no filter, no search term, and no statuses."""
        req = RetrieveRequest()
        assert req.where is None
        assert req.search_term == ""
        assert req.include_status is False

    def test_rejects_an_unknown_field(self) -> None:
        """Should reject a field the request does not have."""
        with pytest.raises(ValidationError):
            RetrieveRequest.model_validate({"order": "name"})
