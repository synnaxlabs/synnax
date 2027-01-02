// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export {
  Cache,
  type CacheParams,
  type DerivedConfig,
  type TableConfig,
} from "@/query/cache";
export { Deleted } from "@/query/deleted";
export { type DeriveTrigger, deriveTrigger } from "@/query/derived";
export { LookupIndex } from "@/query/indexes";
export { list } from "@/query/list";
export {
  type Inline,
  type Inlines,
  mapNamed,
  type NamedRef,
  type References,
} from "@/query/named";
export { isOffline } from "@/query/offline";
export {
  type Cached,
  type ChangeHandler,
  hash,
  isLive,
  type Live,
  requireCorpse,
  type Retrieves,
  type Trigger,
  trigger,
} from "@/query/query";
export {
  addressesOne,
  dropOne,
  keyListZ,
  keysRequest,
  keysRequestZ,
  type OneInput,
  type RequestInput,
  Retriever,
  type RetrieverParams,
} from "@/query/retriever";
export type { space } from "@/query/space";
export type { Listener } from "@/query/streamer";
export {
  type Answer,
  createDeleteListener,
  createFetchListener,
  createSetListener,
  type EntryStatus,
  fetchSurvivors,
  type HydrateMode,
  type IngestOptions,
  type Interceptor,
  isChange,
  type Keyed,
  keyedZ,
  type ListenerSpec,
  partialUpdate,
  type SetOrigin,
  type Stamp,
  Table,
  type TableEvent,
  type TableParams,
  type TableSubscriber,
} from "@/query/table";
export type {
  CreateOptions,
  Data,
  FetchOptions,
  NameOptions,
  Params,
  WriteOptions,
} from "@/query/types";
export { REFERENCE_CHANGE_CHANNEL_NAME, Uses, type UsesConfig } from "@/query/uses";
export {
  optimistic,
  optimisticDelete,
  type OptimisticDeleteParams,
  type OptimisticParams,
  optimisticWrite,
  type OptimisticWriteParams,
  type Rewritable,
  trackWrites,
} from "@/query/write";
