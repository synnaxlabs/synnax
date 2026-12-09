#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from pydantic import BaseModel, ValidationError

from x.http import Header, Path, QueryParam


class Endpoint(BaseModel):
    path: Path


class TestPath:
    def test_reads_a_string(self) -> None:
        assert Endpoint.model_validate({"path": "/a/b"}).path == "/a/b"

    def test_refuses_a_non_string(self) -> None:
        with pytest.raises(ValidationError):
            Endpoint.model_validate({"path": 1})


class TestHeader:
    def test_refuses_an_empty_name(self) -> None:
        with pytest.raises(ValidationError):
            Header(name="")


class TestQueryParam:
    def test_defaults_the_value_to_empty(self) -> None:
        assert QueryParam(parameter="a").value == ""
