// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, ICD } from "@synnaxlabs/pluto";

import { useCreate } from "@/feature/icd/useCreate";
import { useImportNew } from "@/feature/icd/useImport";
import { Command } from "@/platform/command";

const CreateCommand = Command.create({
  key: "icd_create",
  name: "Create ICD",
  aliases: ["new", "packet", "protocol"],
  icon: <ICD.CreateIcon />,
  useVisible: () => Access.useCreateGranted(icd.TYPE_RESOURCE_ID),
  useOnSelect: useCreate,
});

// An import into the new ICD needs the update grant too.
const useImportVisible = (): boolean => {
  const created = Access.useCreateGranted(icd.TYPE_RESOURCE_ID);
  const updated = Access.useUpdateGranted(icd.TYPE_RESOURCE_ID);
  return created && updated;
};

const ImportCommand = Command.create({
  key: "icd_import",
  name: "Import ICD",
  aliases: ["upload", "packet", "protocol"],
  icon: <Icon.Import />,
  useVisible: useImportVisible,
  useOnSelect: useImportNew,
});

export const COMMANDS = [CreateCommand, ImportCommand];
