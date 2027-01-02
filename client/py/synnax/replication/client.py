#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import overload
from uuid import UUID

from pydantic import BaseModel, Field

from freighter import Empty, UnaryClient
from synnax import channel, link, project
from synnax.replication import policy as policy_
from synnax.replication.rules import RuleClient, Target, make_rule
from synnax.replication.types_gen import (
    Applied,
    Destination,
    PolicyKey,
    Preview,
    ProjectPair,
    ProjectPaths,
    ProjectPreview,
    Rule,
    Samples,
)
from synnax.util import key_of
from x.lists import normalize
from x.telem import TimeRange


class _PreviewRequest(BaseModel):
    rule: Rule


class _PreviewProjectsRequest(BaseModel):
    rule: Rule
    projects: list[ProjectPair] | None


class _PreviewProjectsResponse(BaseModel):
    projects: list[ProjectPreview] = Field(default_factory=list)


class _PreviewPathsRequest(BaseModel):
    rule: Rule
    projects: list[project.Key | None]


class _PreviewPathsResponse(BaseModel):
    projects: list[ProjectPaths] = Field(default_factory=list)


class _AppliedRequest(BaseModel):
    keys: list[channel.Key]


class _AppliedResponse(BaseModel):
    applied: list[Applied] = Field(default_factory=list)


class _RetrieveDestinationsRequest(BaseModel):
    links: list[link.Key] | None
    cluster: UUID | None


class _RetrieveDestinationsResponse(BaseModel):
    destinations: list[Destination] = Field(default_factory=list)


class _SetDestinationRequest(BaseModel):
    destination: Destination


class _CopyAgainRequest(BaseModel):
    link: link.Key


class _ReadBackRequest(BaseModel):
    link: link.Key
    time_range: TimeRange | None
    incomplete: bool


class _StopReadBackRequest(BaseModel):
    link: link.Key


class Client:
    """Client for keeping copies of the channels of linked Cores.

    A policy on the Core that gets the copies says what it keeps of each linked Core. It
    makes one rule on each Core that sends, and those rules decide what is copied. For
    the rules of a Core that sends to this one, use the client that
    ``client.links.open`` returns.
    """

    _client: UnaryClient
    policies: policy_.Client
    """The client of the policies that say what this Core keeps of the linked Cores."""
    rules: RuleClient
    """The client of the rules that say which channels go to which Core."""

    def __init__(self, client: UnaryClient) -> None:
        self._client = client
        self.policies = policy_.Client(client)
        self.rules = RuleClient(client)

    @overload
    def preview(self, rule: Rule) -> Preview: ...

    @overload
    def preview(
        self,
        *,
        to: link.Link | link.Key,
        targets: Target | list[Target] | None = None,
        everything: bool = False,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
        policy: PolicyKey | None = None,
    ) -> Preview: ...

    def preview(
        self,
        rule: Rule | None = None,
        *,
        to: link.Link | link.Key | None = None,
        targets: Target | list[Target] | None = None,
        everything: bool = False,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
        policy: PolicyKey | None = None,
    ) -> Preview:
        """Returns what a rule would copy, and what it would change. It saves and copies
        nothing.

        :param rule: The rule to preview. It takes the place of the saved rule of its
            policy, if any. When omitted, a rule is made from the keyword arguments.
        :param to: The link to the Core that gets the copies when ``rule`` is omitted.
        :param targets: The projects, channel folders, and channels whose samples the
            rule copies when ``rule`` is omitted.
        :param everything: True to copy every channel that no nearer rule covers when
            ``rule`` is omitted.
        :param except_: The projects, channel folders, and channels inside the targets
            that the rule leaves out when ``rule`` is omitted.
        :param samples: In what detail the samples are copied when ``rule`` is omitted.
            None copies every sample.
        :param policy: The policy whose saved rule this one replaces when ``rule`` is
            omitted. None is a new policy.
        :raises ValidationError: If the rule is not valid, or if its link or one of its
            targets does not exist.
        :raises AccessDeniedError: If the caller may not read the link, or the samples
            that the rule copies.
        """
        if rule is None:
            rule = make_rule(to, targets, everything, except_, samples, policy)
        return self._client.send(
            "/link/replication/rule/preview", _PreviewRequest(rule=rule), Preview
        )

    @overload
    def preview_projects(
        self, rule: Rule, *, projects: list[ProjectPair] | None = None
    ) -> list[ProjectPreview]: ...

    @overload
    def preview_projects(
        self,
        *,
        to: link.Link | link.Key,
        targets: Target | list[Target] | None = None,
        everything: bool = False,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
        policy: PolicyKey | None = None,
        projects: list[ProjectPair] | None = None,
    ) -> list[ProjectPreview]: ...

    def preview_projects(
        self,
        rule: Rule | None = None,
        *,
        to: link.Link | link.Key | None = None,
        targets: Target | list[Target] | None = None,
        everything: bool = False,
        except_: list[Target] | None = None,
        samples: Samples | None = None,
        policy: PolicyKey | None = None,
        projects: list[ProjectPair] | None = None,
    ) -> list[ProjectPreview]:
        """Returns where on the other Core the copies of a rule would go: one entry for
        each project of this Core with a channel that the rule copies, and how many
        paths there are taken. It asks the other Core. It saves and copies nothing.

        The rule is given as for :meth:`preview`.

        :param projects: Takes the place of the projects picked for the link. None
            keeps the picked ones.
        :returns: The entry of the Global tier first, and then the others by name.
        :raises ValidationError: If the rule is not valid, if two entries of
            ``projects`` hold the same project, or if the link leads back to this Core.
        :raises LinkDown: If the link is down.
        :raises AccessDeniedError: If the caller may not read the link, or the samples
            that the rule copies.
        """
        if rule is None:
            rule = make_rule(to, targets, everything, except_, samples, policy)
        return self._client.send(
            "/link/replication/rule/preview_projects",
            _PreviewProjectsRequest(rule=rule, projects=projects),
            _PreviewProjectsResponse,
        ).projects

    def preview_paths(
        self, rule: Rule, projects: list[project.Key | None]
    ) -> list[ProjectPaths]:
        """Returns the path of each channel that a rule would copy, for the given
        projects of this Core. It does not ask the other Core. It saves and copies
        nothing.

        :param rule: The rule to preview. It takes the place of the saved rule of its
            policy, if any.
        :param projects: The keys of the projects, with None for the Global tier.
        :returns: One entry for each of ``projects``, in the same order.
        :raises ValidationError: If the rule is not valid.
        :raises AccessDeniedError: If the caller may not read the link, or the samples
            that the rule copies.
        """
        return self._client.send(
            "/link/replication/rule/preview_paths",
            _PreviewPathsRequest(rule=rule, projects=projects),
            _PreviewPathsResponse,
        ).projects

    def applied(
        self,
        channels: channel.Key
        | channel.Channel
        | Sequence[channel.Key | channel.Channel],
    ) -> list[Applied]:
        """Returns what the rules of each link do with each channel: which rule copies
        it or leaves it out, why no rule can copy it, or that no rule covers it.

        :param channels: A channel or its key, or a list of them.
        :returns: One entry for each channel and link. Links and rules that the caller
            may not read are absent.
        :raises NotFoundError: If a channel does not exist.
        :raises AccessDeniedError: If the caller may not read a channel.
        """
        crude = channels if isinstance(channels, Sequence) else [channels]
        keys = [
            key_of("channel", c) if isinstance(c, channel.Channel) else c for c in crude
        ]
        return self._client.send(
            "/link/replication/rule/applied",
            _AppliedRequest(keys=keys),
            _AppliedResponse,
        ).applied

    def retrieve_destinations(
        self,
        links: link.Key | list[link.Key] | None = None,
        *,
        cluster: UUID | None = None,
    ) -> list[Destination]:
        """Returns what holds for all copies over each link, with the defaults for a
        link with nothing set.

        :param links: The key of a link, or a list of keys. None is every link that the
            caller may read.
        :param cluster: The cluster key of the Core that the links lead to, as of their
            last contact. None is any Core.
        :raises AccessDeniedError: If the caller may not read one of ``links``.
        """
        return self._client.send(
            "/link/replication/destination/retrieve",
            _RetrieveDestinationsRequest(
                links=None if links is None else normalize(links), cluster=cluster
            ),
            _RetrieveDestinationsResponse,
        ).destinations

    def set_destination(self, destination: Destination) -> None:
        """Sets what holds for all copies over a link, in place of what the link has.

        :param destination: What holds for the link that it names.
        :raises ValidationError: If the link does not exist, or if two entries hold the
            same project.
        :raises AccessDeniedError: If the caller may not set it.
        """
        self._client.send(
            "/link/replication/destination/set",
            _SetDestinationRequest(destination=destination),
            Empty,
        )

    def copy_again(self, link: link.Key) -> None:
        """Makes the old data on the other Core what the rules of a link say now, for
        all that this Core still has, also what a person deleted there. Where a rule
        copies less detail now, this deletes the full samples there. What only the other
        Core still has stays.

        :param link: The key of the link.
        :raises LinkDown: If the link is down and only the other Core can tell which
            Core it is.
        :raises ValidationError: If the link leads back to this Core, or if another link
            copies to the same Core.
        :raises AccessDeniedError: If the caller may not update what holds for the
            link.
        """
        self._client.send(
            "/link/replication/copy_again", _CopyAgainRequest(link=link), Empty
        )

    def read_back(
        self,
        link: link.Key,
        time_range: TimeRange | None = None,
        *,
        incomplete: bool = False,
    ) -> None:
        """Starts to bring back the samples that the other Core holds a copy of and this
        Core does not have. It needs no rule. The status of the copies shows how far it
        is.

        :param link: The key of the link to the Core that holds the copies.
        :param time_range: The time of the samples. None is all time.
        :param incomplete: Also brings back copies that did not always get every
            sample, such as averages.
        :raises ValidationError: If the time range is empty, if the link leads back to
            this Core, or if another link copies to the same Core.
        :raises LinkDown: If the link is down and only the other Core can tell which
            Core it is.
        :raises AccessDeniedError: If the caller may not update what holds for the
            link.
        """
        self._client.send(
            "/link/replication/read_back",
            _ReadBackRequest(link=link, time_range=time_range, incomplete=incomplete),
            Empty,
        )

    def stop_read_back(self, link: link.Key) -> None:
        """Ends what ``read_back`` started, and makes the status forget which samples it
        missed. The samples that came back stay. It does nothing without a read-back.

        :param link: The key of the link.
        :raises AccessDeniedError: If the caller may not update what holds for the
            link.
        """
        self._client.send(
            "/link/replication/stop_read_back", _StopReadBackRequest(link=link), Empty
        )
