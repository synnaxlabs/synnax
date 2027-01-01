// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  IConfigurationService,
  type IEditorOverrideServices,
  ILogService,
  SyncDescriptor,
} from "@codingame/monaco-vscode-api/services";
import { StandaloneConfigurationService } from "@codingame/monaco-vscode-api/vscode/vs/editor/standalone/browser/standaloneServices";

import { ZERO_OPTIONS } from "@/code/options";

// Monaco writes the options of each new editor into the one configuration of the page,
// and every open editor then takes each option that it does not set itself. Only
// editors call updateValues, so dropping those writes keeps their options apart.
class ConfigurationService extends StandaloneConfigurationService {
  constructor(logService: ILogService) {
    super(logService);
    // Monaco reads some options, such as the colors of bracket pairs, only from here.
    void super.updateValues(
      Object.entries(ZERO_OPTIONS).map(([key, value]) => [`editor.${key}`, value]),
    );
  }

  override updateValues(): Promise<void> {
    return Promise.resolve();
  }

  override updateValue(key: string, value: unknown): Promise<void> {
    return super.updateValues([[key, value]]);
  }
}

// Tells Monaco which service the constructor takes. Monaco does this with a decorator.
ILogService(ConfigurationService, undefined, 0);

/** @returns the configuration service that keeps the options of each editor its own. */
const getServiceOverride = (): IEditorOverrideServices => ({
  [IConfigurationService.toString()]: new SyncDescriptor(
    ConfigurationService,
    [],
    true,
  ),
});

export default getServiceOverride;
