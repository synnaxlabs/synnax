#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import pathlib
from typing import Any

import pytest

from x import telem

_VECTORS_PATH = (
    pathlib.Path(__file__).parents[2] / "testdata" / "telem" / "video_sample.json"
)
"""The frames that every language encodes and decodes."""

_VECTORS = json.loads(_VECTORS_PATH.read_text(encoding="utf-8"))


def _frame(vector: dict[str, Any]) -> telem.VideoSample:
    return telem.VideoSample(
        data=bytes.fromhex(vector["data"]),
        codec=telem.VideoCodec(vector["codec"]),
        keyframe=vector["keyframe"],
    )


@pytest.mark.telem
class TestVideoSample:
    @pytest.mark.parametrize("vector", _VECTORS["frames"], ids=lambda v: v["name"])
    def test_encode(self, vector: dict[str, Any]) -> None:
        """Should encode a frame to its sample"""
        assert _frame(vector).encode() == bytes.fromhex(vector["sample"])

    @pytest.mark.parametrize("vector", _VECTORS["frames"], ids=lambda v: v["name"])
    def test_decode(self, vector: dict[str, Any]) -> None:
        """Should decode a sample to its frame"""
        sample = bytes.fromhex(vector["sample"])
        assert telem.VideoSample.decode(sample) == _frame(vector)

    @pytest.mark.parametrize("vector", _VECTORS["invalid"], ids=lambda v: v["name"])
    def test_decode_invalid(self, vector: dict[str, Any]) -> None:
        """Should raise a ValueError for a sample that holds no frame"""
        with pytest.raises(ValueError, match=vector["error"]):
            telem.VideoSample.decode(bytes.fromhex(vector["sample"]))

    def test_series(self) -> None:
        """Should keep the bytes of each sample in a series"""
        samples = [_frame(v).encode() for v in _VECTORS["frames"]]
        s = telem.Series(samples, data_type=telem.DataType.VIDEO)
        assert s.data_type == telem.DataType.VIDEO
        assert len(s) == len(samples)
        assert s[0] == samples[0]
        assert list(s) == samples

    def test_series_rejects_non_bytes(self) -> None:
        """Should reject a sample that is not bytes in a video series"""
        with pytest.raises(TypeError, match="a video series accepts only bytes"):
            telem.Series(["a"], data_type=telem.DataType.VIDEO)
