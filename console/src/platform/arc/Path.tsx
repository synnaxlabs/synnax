// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { useFolders } from "@/platform/arc/useFolders";
import { Handle } from "@/platform/handle";

export interface PathProps {
  folder?: arc.folder.Key;
  handle: string;
}

/** The path that an import names the Arc by. */
export const Path = ({ folder, handle }: PathProps): ReactElement => {
  const folders = useFolders(folder);
  return (
    <Handle.Path
      path={folders && [...folders.map((f) => f.handle), handle].join(".")}
    />
  );
};
