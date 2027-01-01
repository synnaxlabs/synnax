// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <string>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/synnax.h"
#include "x/cpp/strings/strings.h"

#include "driver/opcua/certificate/records.h"

namespace driver::opcua::certificate {
namespace {
const std::string CURRENT_NAME = "OPC UA Driver certificate";
const std::string NEXT_NAME = "next OPC UA Driver certificate";

synnax::certificate::Details details_of(const x::x509::Certificate &cert) {
    return {
        .subject = cert.subject(),
        .issuer = cert.issuer(),
        .not_before = cert.not_before(),
        .not_after = cert.not_after(),
        .sha1 = cert.sha1(),
        .sha256 = cert.sha256(),
    };
}
}

Records::Records(
    std::shared_ptr<Store> store,
    std::shared_ptr<synnax::Synnax> client,
    const synnax::rack::Key rack
):
    store(std::move(store)), client(std::move(client)), rack(rack) {}

x::errors::Error Records::sync(const std::string &rack_name) {
    auto [ids, err] = this->store->list();
    if (err) return err;
    std::vector<synnax::certificate::FileCertificate> wanted;
    std::vector<std::pair<std::string, std::string>> state;
    // The Core refuses a name with whitespace at an end.
    const std::string rack_prefix(x::strings::trim_unicode(rack_name));
    const auto prefix = rack_prefix.empty() ? "" : rack_prefix + " ";
    for (std::size_t i = 0; i < ids.size(); i++) {
        synnax::certificate::FileCertificate file;
        file.name = prefix + (i == 0 ? CURRENT_NAME : NEXT_NAME);
        file.path = this->store->cert_path(ids[i]).string();
        file.details = details_of(ids[i].certificate);
        file.rack = this->rack;
        state.emplace_back(file.name, file.path);
        wanted.push_back(std::move(file));
    }
    if (this->synced == state) return x::errors::NIL;
    auto [records, retrieve_err] = this->client->certificates.retrieve(
        synnax::certificate::Where{.racks = this->rack}
    );
    if (retrieve_err) return retrieve_err;
    std::vector<synnax::certificate::Key> stale;
    std::vector<std::pair<synnax::certificate::Key, std::string>> renamed;
    for (const auto &record: records) {
        const auto &file = std::get<synnax::certificate::FileCertificate>(record);
        // A match by filename, not by folder, also finds the records of an earlier
        // state directory.
        if (!Store::is_cert_file(file.path)) continue;
        const auto match = std::ranges::find(
            wanted,
            file.path,
            &synnax::certificate::FileCertificate::path
        );
        // A second record of one file, such as one from a save whose reply was lost,
        // is stale.
        if (match == wanted.end() || !match->key.is_nil()) {
            stale.push_back(file.key);
            continue;
        }
        match->key = file.key;
        if (match->name != file.name) renamed.emplace_back(file.key, match->name);
    }
    if (!stale.empty())
        if (const auto del_err = this->client->certificates.del(stale)) return del_err;
    for (const auto &[key, name]: renamed)
        // Another rack can hold the name, so the record keeps its own.
        if (const auto rename_err = this->client->certificates.rename(key, name);
            rename_err && !rename_err.matches(x::errors::VALIDATION))
            return rename_err;
    for (auto &file: wanted) {
        if (!file.key.is_nil()) continue;
        synnax::certificate::Certificate c = std::move(file);
        if (const auto create_err = this->client->certificates
                                        .create(c, "", {.rename_if_taken = true}))
            return create_err;
    }
    this->synced = std::move(state);
    return x::errors::NIL;
}
}
