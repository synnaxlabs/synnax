#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel, field_validator

from synnax.telem import DataType

SCAN_TYPE = "opc_scan"
BROWSE_COMMAND_TYPE = "browse"
BROWSE_VARIABLES_COMMAND_TYPE = "browse_variables"


class Node(BaseModel):
    """A node that a browse found under its parent.

    Attributes:
        node_id: The ID of the node, such as ``ns=2;s=Tank1``.
        name: The display name of the node.
        node_class: The OPC UA class of the node, such as ``Object`` or ``Variable``.
        data_type: The type of the values of the node. None when no Synnax type holds
            them.
        is_array: Whether the value of the node is an array.
        field: The path to a member of the structure value of the node, or empty for
            the node itself.
    """

    node_id: str
    name: str
    node_class: str
    data_type: DataType | None = None
    is_array: bool = False
    field: str = ""

    @field_validator("data_type", mode="before")
    @classmethod
    def _empty_to_none(cls, v: object) -> object:
        return None if v == "" else v


class BrowseResult(BaseModel):
    """The children of a node.

    Attributes:
        nodes: The children.
        truncated: Whether the Driver stopped at a limit before it found every child.
        warning: Why the nodes leave out children or structure members of the parent.
            None when the Driver left out none.
    """

    nodes: list[Node]
    truncated: bool = False
    warning: str | None = None


class Variable(Node):
    """A variable that a search found under a node.

    Attributes:
        path: The browse names of the nodes from the searched node to the variable.
    """

    path: list[str]


class BrowseVariablesResult(BaseModel):
    """The variables under a node, at any depth.

    Attributes:
        variables: The variables.
        truncated: Whether the Driver stopped at a limit before it found every
            variable.
        skipped: Why variables are missing, for each object that did not list all its
            nodes.
    """

    variables: list[Variable]
    truncated: bool = False
    skipped: list[str] = []
