// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { access } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";

const BUILTIN = new Map<string, Icon.ReactElement>([
  ["Owner", <Icon.Settings key="owner" />],
  ["Engineer", <Icon.Safety key="engineer" />],
  ["Operator", <Icon.Control key="operator" />],
  ["Viewer", <Icon.Visible key="viewer" />],
  ["Managing Core with backups", <Icon.Safety key="managing-core-with-backups" />],
  ["Viewer with backups", <Icon.Visible key="viewer-with-backups" />],
  ["Driver", <Icon.Rack key="driver" />],
]);

/** Returns the icon of a built-in role, or a generic role icon for any other role. */
export const icon = ({ name }: Pick<access.role.Role, "name">): Icon.ReactElement =>
  BUILTIN.get(name) ?? <Icon.Role />;
