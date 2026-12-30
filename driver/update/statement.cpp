// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <array>
#include <fstream>
#include <memory>
#include <optional>
#include <sstream>
#include <string_view>
#include <type_traits>

#include "openssl/err.h"
#include "openssl/evp.h"

#include "x/cpp/base64/base64.h"
#include "x/cpp/json/json.h"

#include "driver/update/statement.h"

namespace driver::update {
namespace {
constexpr std::string_view STATEMENT_TYPE = "synnax-release";

// The same keys as core/pkg/release/release.go.
const std::string ED25519_KEY = "wgkDiRGa4D0nkhcFBL81lK7EPCUzXLSZBrn7dwtSbpU=";
const std::string
    MLDSA_KEY = "cCcftfOK8LsLzSgZrpZKe7SjC/2F0EBFgNb7/CnMD5E2V6JlmxSQlyVXFqA1vM2M6tl6m0"
                "DSe7pvJN5ZAQ6SpzhqQs2/iGVby3oIOzGe7u3RahzFt2SOuFroUmOFUnnNm12mtu8gZ59o"
                "F/9/+FxLsYnz53jWyC0+e7ForeNi+LYKkAZL5U8RxZImrGD99wTcMS96KzIUxoGFEdYwou"
                "eyP4zTL/N4Qk9v7k8YrjvChmyLny8PUQWIPG7oG7rEFRRBasm7zxroE6wRBZtn9VIrm8cC"
                "1w1C5+WImxjav7PeeQONtR4bfm/E29yQa6mQUpIQviNMF3ZQyAtLWnwseWLYbpjZLfX1Wt"
                "udFjii7S4GE7Jj6xZxgk1+W6C/cO8Gec7ZmEwbyArpaLx68p4P+B2XdMD63HTncpWPxir/"
                "5VnwyOaCMbmWFOaun0YA06l2TumWbvrabO5gV+KL/8DO3fI1B61MrtgfFAxKhsix/DJhiG"
                "joCZQnviMYDG2Q83tKLaU0jKbAuDslLtIi1vEoe22z/owQZHAeHiMaaiMeaj9vmZP2GHZH"
                "ZTgXQQOhuACSYLbSLBL2y4q4fOJ7W2JbMUEabTc9s0xzoA64b/zlyII+GfjCTN7hGSQDvn"
                "1T4uV1O2X2ooykbXfqS2dp1yKEYd1gpnkG3dqZsKSSQrcpR9TnQj4mCLuVVUr+TWu0cApj"
                "A3uB9mFkInQggq0WrF1+BVEXjGKco7yPiiAMmRSjpGNygmmHqV+9x/KGzqWsALVHn4OR5Y"
                "Jh7uRGPtPxZUOFks7Kz43Y9GC2V0W3VgKb6uuyYRwMJyBvxxuaLuNNVyQ6mD0AmyAX9O0o"
                "GIkrxaEjb1EDsZFoCtryTEkM+JWnQdNE4ssqPR3e+hqu2j/pjzLxQd5jGDj+PDWq1/AYZE"
                "Q8Kwc+mqbdtRWIr5uNjS0tyHct4SzYStkz30c9xGUkgRfmZnWuZtmkZmQ1Is8+5dOEIKtZ"
                "iWn/4BRN//MVaROZ4lronIFpwsa579Js2pWubqDA3aoE5Y6Zz2u/1pS5aysRuGk4WTrcPw"
                "QINis7f1tIxz49yaKgwomqDZPETQFXjwMlDOB3qgx1wTIaT6rphfobaaztKfL78HXNYp/n"
                "hun3xuvPeqnnb8mRaWcInfHv9l7+K63aN1IIRS2eiveb8JayujLMC8sn8RA+o12pCut1qn"
                "BwGYQW+gdkZs16/F8k3Dz4IxuV3KxSxrtkkGyDdk9lwEKpCBmqPMRct1wmPgtwdBfpTD9P"
                "MeAzevy8oQ+B5reK3HzxTnIMGbZIF64as0BhfaDPCjppjMcQizguc09PZO2rm9ww0oweE9"
                "rB+7ZUqtVWTwGoMKvHXqGkeIAYKMJF2BgCiLG/EQp5CO5bdJQxsKmJc6k3ZxwwuYxslkmS"
                "Nxkg8f2Mh+p8cQKusi98e3dM3I+XtDwLHnNcoWt3vWkzgfvkg+MgxAhiHSnvTdIBIKq4e3"
                "w4046LsHZVEoz+wo0CHozNkPlG7r291d3gtx7CnG+vqbCEegA7aJNdtp0i9NXvNfR8ZFdE"
                "dF1lctLjCcK5U+UmD7d0YlxevtijcCo4XXbmZwbbt6GtOnaz8b+kiUQVUwQCxNpb8yJVUe"
                "v3k/DpkaEkE+F8ayLlJzyohjIICqIwLS7nxn2VqZTdUcN4fCER3lVDR4nsI/xYHqMltmSR"
                "aUB8DAHNWigTmrIAXDfqksSctmfUeL39J93L3iF26UnGt2ulEuuPrOAiRIfhMQjrHKUmh/"
                "wi1EeU4W+VFNkCaUvBvxuYY5cnRaxaTp82Hotcy5mMaYPWkLYmelzpyImHWwKxclRv1S7a"
                "2lw6nz0eBFRjH3qB5s4CXas+KPH5MYXDf2IObJfUG6BBj2yLCTSmnwCUUE4EJnRUFghkHj"
                "d8PscG0gKL5FyDxDtKcoH/xXuCofXkcYspLMmj8XeZL9EujB2KcO/O8rOKQVutqWyf5mjn"
                "mxHuGnUrdBqa4O0TolgSV3hnz5iVRum/F/SHaRLQhRIgRKgvWXs1aotcGpg6KnhGCdSD9Q"
                "j41q5KAvH8EzMIiMjA/n4CsRbH3sBGDQx7KiMbTZI60NHotXFxpAiNR9B9m5/9RIhagHoi"
                "YX1Nk4s0nxAMqDlsfs63jXT4aJaPjDIQxItQsSKEWh/54/3oDnle7jSf+aV+bMw+u2twQT"
                "MfxE4JkXArUEjBZ5Yas6yVkHkQUJNUeYXyob4L7MD1QFM7aaEjM6ejmH32jrKy4gBuiAzF"
                "ZzTgrXR6c+bDCxFt9Wqy1p1KnkjWq40NjBAw0lkIxPI+EJrr6jwptn3aYWBzdZp8UyGAMc"
                "HvFGCS3fYg3T0Pjh8leJa0vhfJPwvQJGpDyne68UuT8MnUY773M/p/vdcqAuTYXtevRr9M"
                "o96ryWxwmwE+BOU6kyeDzsX9dMXPTmlwJfWCeNHfroGKWRAcn/Esfo/qx6MuO8IYMLkyS6"
                "x+D4prF3H+DUdN5CxoGnvSbon0NRIUizlM8HZldAz9qhjp2qUIt+Ap1/R1alsmY6yPcK/D"
                "Jvuxhb+ahD95/b7JDkdpEmO/qurRlBWYDwMrNy6K1va818M/6dgiymkVysDis8sUxNyphR"
                "Pn6SSQZmVTGN8AH/alOjas9QLTUk+5XhhPHVIi9Z1f5fBNpBXUrWttahDr5pf5tsQkQ1XH"
                "CUSFLbNvaJw8D4WmbNNFJDJ3kEoN0PwJacgMiyGTyj5Mdt+U16/oGZL1zMvXwHGy0TULqy"
                "mCD1LnhPYrGfLhJu9T34hlZXCqRY79ZrIRyGNq1redumTaBFSUyZ0DZaaTk5lZOE4hvD1O"
                "Lt2RmvBLNuYjfdu0so+TBHcsMbOV+0jLrLQe9BbiHK1e81IenlZX2R1O76k06chchYho/3"
                "YQ/0ovH+UmAmSExm0en5iIf+o2JDebBPrQHQZduG17pU6XDPF0pwozK057Qs8TFkuynT6e"
                "ubLpDPuBavX/gWxzlESw9gH+PX7gqcB/irgINYM0kF9Qn9j2+X5RdGKpFcZH41JKMArLad"
                "B1np4BcmCMT40uGAoYF0dDn/BXevkubxFa99sxcfSMuO3LOb0BZHFWDlhtRil6RFX7t71d"
                "rvICux2qwPfIC3UXtC2CTwHThSVbAga7aombn6mHJsiXUFu/7kVfHSIt4n4pGOfYDdkdfh"
                "aLw7GyWDm5taaMQ1IIRu5N6Zm/nV1b7fxOaIMcGdC/0CPRjKN0my2/u4h8A6KJu9cToRwO"
                "xZd10c2X2tH0uoLnA3L47I8xhLzaXRAg7C6nEOCdiY9QTSBBPR6jgYlgsYfxbyKPDiS+Qw"
                "thhK3fHeE3Yi+3inMiJ/6z/0z89RmwPL7b72PQYuXiUQjja+BlNmd6lusgrpKvQnBjfxas"
                "2GIB4jsTFVOmTl7Y8BXp2tF+esLVyn3RGCXiY8qjjf2zH2QVLFtofaqOC++UAXmZAgvXQo"
                "9Ft41kgUJ9+4ptRWPDwfvabp71";

template<typename T, void (*Free)(T *)>
using Owned = std::unique_ptr<T, std::integral_constant<decltype(Free), Free>>;
using Key = Owned<EVP_PKEY, EVP_PKEY_free>;
using Digest = Owned<EVP_MD_CTX, EVP_MD_CTX_free>;

/// @returns the bytes of base64url text with no padding, or nullopt for other text.
std::optional<std::string> decode_url(std::string text) {
    if (text.find_first_of("+/=") != std::string::npos) return std::nullopt;
    std::ranges::replace(text, '-', '+');
    std::ranges::replace(text, '_', '/');
    text.append((4 - text.size() % 4) % 4, '=');
    auto [bytes, err] = x::base64::decode_strict(text);
    if (err) return std::nullopt;
    return bytes;
}

/// @returns the JSON object that part encodes, or nullopt when it holds none.
std::optional<x::json::json> decode_part(const std::string &part) {
    const auto text = decode_url(part);
    if (!text.has_value()) return std::nullopt;
    auto value = x::json::json::parse(*text, nullptr, false);
    if (!value.is_object()) return std::nullopt;
    return value;
}

/// @returns true if value holds the string want at field.
bool holds(
    const x::json::json &value,
    const std::string &field,
    const std::string_view want
) {
    const auto it = value.find(field);
    return it != value.end() && it->is_string() &&
           it->get_ref<const std::string &>() == want;
}

const unsigned char *bytes(const std::string &text) {
    return reinterpret_cast<const unsigned char *>(text.data());
}

/// @returns true if signature is the signature of message by the public key.
bool signed_by(
    const std::string &alg,
    const std::string &key_text,
    const std::string &message,
    const std::string &signature
) {
    const auto [raw, err] = x::base64::decode_strict(key_text);
    if (err) return false;
    const Key key(EVP_PKEY_new_raw_public_key_ex(
        nullptr,
        alg.c_str(),
        nullptr,
        bytes(raw),
        raw.size()
    ));
    const Digest ctx(EVP_MD_CTX_new());
    const bool valid = key != nullptr && ctx != nullptr &&
                       EVP_DigestVerifyInit_ex(
                           ctx.get(),
                           nullptr,
                           nullptr,
                           nullptr,
                           nullptr,
                           key.get(),
                           nullptr
                       ) == 1 &&
                       EVP_DigestVerify(
                           ctx.get(),
                           bytes(signature),
                           signature.size(),
                           bytes(message),
                           message.size()
                       ) == 1;
    ERR_clear_error();
    return valid;
}

/// @returns true if line is a statement of want that a key of keys signed with alg.
bool verify_line(
    const std::string &alg,
    const std::map<std::string, std::string> &keys,
    const std::string &line,
    const Statement &want
) {
    const auto first = line.find('.');
    if (first == std::string::npos) return false;
    const auto second = line.find('.', first + 1);
    if (second == std::string::npos) return false;
    const auto header = decode_part(line.substr(0, first));
    if (!header.has_value() || !holds(*header, "alg", alg) ||
        !holds(*header, "typ", STATEMENT_TYPE))
        return false;
    const auto key = std::ranges::find_if(keys, [&header](const auto &entry) {
        return holds(*header, "kid", entry.first);
    });
    if (key == keys.end()) return false;
    const auto signature = decode_url(line.substr(second + 1));
    if (!signature.has_value() ||
        !signed_by(alg, key->second, line.substr(0, second), *signature))
        return false;
    const auto payload = decode_part(line.substr(first + 1, second - first - 1));
    if (!payload.has_value() || !holds(*payload, "file", want.file) ||
        !holds(*payload, "version", want.version))
        return false;
    const auto hash = payload->find("sha512");
    return hash != payload->end() && hash->is_string() &&
           decode_url(hash->get<std::string>()) == want.sha512;
}

x::errors::Error verify_text(
    const std::string &alg,
    const std::map<std::string, std::string> &keys,
    const std::string &text,
    const Statement &want
) {
    std::istringstream lines(text);
    for (std::string line; std::getline(lines, line);) {
        if (line.ends_with('\r')) line.pop_back();
        if (verify_line(alg, keys, line, want)) return x::errors::NIL;
    }
    return x::errors::Error(
        SIGNATURE_ERROR,
        "no trusted " + alg + " statement for " + want.file
    );
}
}

const Keys &release_keys() {
    static const Keys keys{{{"1", ED25519_KEY}}, {{"1", MLDSA_KEY}}};
    return keys;
}

x::errors::Error verify(
    const Keys &keys,
    const std::string &ed25519,
    const std::string &mldsa,
    const Statement &want
) {
    if (const auto err = verify_text("Ed25519", keys.ed25519, ed25519, want))
        return err;
    return verify_text("ML-DSA-87", keys.mldsa, mldsa, want);
}

std::pair<std::string, x::errors::Error> sha512(const std::filesystem::path &path) {
    const auto failed = [&path](const std::string &cause) {
        return std::pair<std::string, x::errors::Error>{
            {},
            x::errors::Error(
                x::errors::UNEXPECTED,
                "failed to hash " + path.string() + ": " + cause
            )
        };
    };
    std::ifstream file(path, std::ios::binary);
    if (!file) return failed("cannot open the file");
    const Digest ctx(EVP_MD_CTX_new());
    if (ctx == nullptr || EVP_DigestInit_ex(ctx.get(), EVP_sha512(), nullptr) != 1)
        return failed("SHA-512 is not available");
    std::array<char, 1 << 16> buffer{};
    while (file.read(buffer.data(), buffer.size()) || file.gcount() > 0)
        if (EVP_DigestUpdate(ctx.get(), buffer.data(), file.gcount()) != 1)
            return failed("SHA-512 failed");
    if (file.bad()) return failed("cannot read the file");
    std::string hash(EVP_MAX_MD_SIZE, '\0');
    unsigned int size = 0;
    if (EVP_DigestFinal_ex(
            ctx.get(),
            reinterpret_cast<unsigned char *>(hash.data()),
            &size
        ) != 1)
        return failed("SHA-512 failed");
    hash.resize(size);
    return {hash, x::errors::NIL};
}
}
