#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID

from pydantic import BaseModel

import synnax.channel.payload as channel
from synnax import project as project_
from synnax.telem import Size, TimeRange


class RangeLoss(BaseModel):
    """What a delete takes from a range.

    Attributes:
        key: The key of the range.
        name: The name of the range.
        size: The disk space of the samples in the range that the delete takes.
    """

    key: UUID
    name: str
    size: Size


class DeletePreview(BaseModel):
    """What a delete would take. The sizes are estimates, because the Core reads no
    samples for them.

    Attributes:
        size: The disk space of the samples that the delete takes.
        freed: The disk space that the delete gives back. It can be less than size,
            because a file with samples that stay gives back space only once enough of
            it is deleted. It can be more than size, because it counts what earlier
            deletes left in the same files.
        in_ranges: The part of size that lies in ranges, those of hidden_ranges
            included. Samples in more than one range count once.
        ranges: The ranges that lose samples and that the user can see, in the order of
            their starts.
        hidden_ranges: How many ranges lose samples that the user cannot see.
    """

    size: Size
    freed: Size
    in_ranges: Size
    ranges: list[RangeLoss]
    hidden_ranges: int


class Usage(BaseModel):
    """The disk space of samples.

    Attributes:
        size: The disk space of the samples in the time ranges.
        deleted: The disk space that deleted samples, at any time, still use in files
            that hold other samples.
        stored: The time from the first to the last sample. None with no samples.
    """

    size: Size
    deleted: Size
    stored: TimeRange | None = None


class ChannelUsage(Usage):
    """The disk space of the samples of a channel.

    Attributes:
        key: The key of the channel.
    """

    key: channel.Key


class DiskSpace(BaseModel):
    """The space of the disk that holds the samples of a Core.

    Attributes:
        size: The size of the disk.
        free: The space that the Core can still use.
        reserve: The free space at which the Core stops saving samples. With zero it
            never stops.
    """

    size: Size
    free: Size
    reserve: Size


class DiskUsage(BaseModel):
    """The disk space of the samples of channels. The size of a time range is an
    estimate, because the Core reads no samples for it.

    Attributes:
        channels: The usage of each channel, in the order of their keys.
        clocks: The usage of the timestamps that the Core stores for the channels in no
            channel. Timestamps that also time other channels count in full.
        time_ranges: The size of the samples and their timestamps in each time range
            asked for, in the same order.
        unread: The channels whose sizes can be too low, because the Core could not
            read all the records of their files.
        disk: The space of the disk that holds the samples. None for a Core that keeps
            its samples in memory, or that cannot read the size of its disk.
    """

    channels: list[ChannelUsage]
    clocks: Usage
    time_ranges: list[Size]
    unread: list[channel.Key]
    disk: DiskSpace | None = None


class DiskUsageRequest(BaseModel):
    keys: list[channel.Key]
    names: list[str]
    project: project_.Key | None = None
    time_ranges: list[TimeRange]
    deletable: bool = False
