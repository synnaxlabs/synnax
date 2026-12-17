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
#include <cctype>
#include <cstdint>
#include <ctime>
#include <iterator>
#include <limits>
#include <memory>
#include <optional>
#include <string>
#include <type_traits>
#include <utility>
#include <vector>

#include "x/cpp/date/date.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/x509/x509.h"

#include "openssl/asn1.h"
#include "openssl/bio.h"
#include "openssl/decoder.h"
#include "openssl/err.h"
#include "openssl/evp.h"
#include "openssl/objects.h"
#include "openssl/pem.h"
#include "openssl/x509.h"
#include "openssl/x509v3.h"

namespace x::x509 {
namespace {
constexpr std::string_view PEM_HEADER = "-----BEGIN CERTIFICATE-----";
constexpr std::string_view PEM_FOOTER = "-----END CERTIFICATE-----";

template<typename T, void (*Free)(T *)>
using Owned = std::unique_ptr<T, std::integral_constant<decltype(Free), Free>>;

/// @returns true if data starts as a DER certificate: a SEQUENCE tag, then a long-form
/// length. Text cannot start this way, since 0x81 to 0x84 never follow an ASCII byte in
/// UTF-8.
bool is_der(const std::string_view data) {
    if (data.size() < 2 || static_cast<unsigned char>(data[0]) != 0x30) return false;
    const auto length = static_cast<unsigned char>(data[1]);
    return length >= 0x81 && length <= 0x84;
}

/// @returns the reason for the first error on the OpenSSL error queue, and clears the
/// queue. The first error is the cause, and the others wrap it.
std::string openssl_message() {
    const char *reason = ERR_reason_error_string(ERR_peek_error());
    ERR_clear_error();
    if (reason == nullptr) return "unknown error";
    return reason;
}

/// @returns the time, clamped as the Core clamps it to the range of a Timestamp: from
/// the Unix epoch to the largest Timestamp. A certificate may expire in 9999.
std::optional<telem::Timestamp> to_timestamp(const ASN1_TIME *time) {
    std::tm t{};
    if (ASN1_TIME_to_tm(time, &t) != 1) return std::nullopt;
    const int64_t days = date::days_from_civil({
        static_cast<uint16_t>(t.tm_year + 1900),
        static_cast<uint8_t>(t.tm_mon + 1),
        static_cast<uint8_t>(t.tm_mday),
    });
    const int64_t seconds = days * 86400 + int64_t{t.tm_hour} * 3600 +
                            int64_t{t.tm_min} * 60 + t.tm_sec;
    const int64_t max_seconds = std::numeric_limits<int64_t>::max() /
                                telem::SECOND.nanoseconds();
    if (seconds < 0) return telem::Timestamp(0);
    if (seconds > max_seconds) return telem::Timestamp::max();
    return telem::Timestamp(seconds * telem::SECOND);
}

constexpr std::string_view LOWER_HEX = "0123456789abcdef";
constexpr std::string_view UPPER_HEX = "0123456789ABCDEF";

/// @returns the bytes as hex in the given digits.
template<typename Bytes>
std::string hex(const Bytes &bytes, const std::string_view digits = LOWER_HEX) {
    std::string out;
    out.reserve(std::size(bytes) * 2);
    for (const unsigned char b: bytes) {
        out.push_back(digits[b >> 4]);
        out.push_back(digits[b & 0x0F]);
    }
    return out;
}

/// @returns the hash of data with the named digest.
template<size_t N>
std::array<unsigned char, N> digest(const std::string &data, const EVP_MD *md) {
    std::array<unsigned char, N> hash{};
    EVP_Digest(data.data(), data.size(), hash.data(), nullptr, md, nullptr);
    return hash;
}

/// @brief one attribute of a distinguished name.
struct Attribute {
    /// @brief the attribute type as a dotted OID, such as "2.5.4.3".
    std::string oid;
    /// @brief the value as UTF-8 when text is true, or else "#" and the hex of its DER.
    std::string value;
    /// @brief true when the value is a string type that decodes to UTF-8.
    bool text = true;
};

void append_utf8(std::string &out, const uint32_t code_point) {
    if (code_point < 0x80) {
        out.push_back(static_cast<char>(code_point));
    } else if (code_point < 0x800) {
        out.push_back(static_cast<char>(0xC0 | (code_point >> 6)));
        out.push_back(static_cast<char>(0x80 | (code_point & 0x3F)));
    } else {
        out.push_back(static_cast<char>(0xE0 | (code_point >> 12)));
        out.push_back(static_cast<char>(0x80 | ((code_point >> 6) & 0x3F)));
        out.push_back(static_cast<char>(0x80 | (code_point & 0x3F)));
    }
}

bool printable(const unsigned char c) {
    return std::isalnum(c) != 0 || (c >= '\'' && c <= ')') || (c >= '+' && c <= '/') ||
           c == ' ' || c == ':' || c == '=' || c == '?' || c == '*' || c == '&';
}

/// @returns the value of a string type as UTF-8, read as Go's crypto/x509 reads it, or
/// nothing when Go refuses it.
std::optional<std::string> decode_text(const int tag, std::string_view value) {
    switch (tag) {
        case V_ASN1_T61STRING: {
            std::string out;
            for (const unsigned char c: value)
                append_utf8(out, c);
            return out;
        }
        case V_ASN1_PRINTABLESTRING:
            if (!std::ranges::all_of(value, printable)) return std::nullopt;
            return std::string(value);
        case V_ASN1_UTF8STRING:
            if (!strings::valid_utf8(value)) return std::nullopt;
            return std::string(value);
        case V_ASN1_IA5STRING:
            if (!std::ranges::all_of(value, [](const unsigned char c) {
                    return c < 0x80;
                }))
                return std::nullopt;
            return std::string(value);
        case V_ASN1_NUMERICSTRING:
            if (!std::ranges::all_of(value, [](const unsigned char c) {
                    return (c >= '0' && c <= '9') || c == ' ';
                }))
                return std::nullopt;
            return std::string(value);
        case V_ASN1_BMPSTRING: {
            if (value.size() % 2 != 0) return std::nullopt;
            if (value.ends_with(std::string_view("\0\0", 2))) value.remove_suffix(2);
            std::string out;
            for (size_t i = 0; i < value.size(); i += 2) {
                const uint32_t unit = static_cast<unsigned char>(value[i]) << 8 |
                                      static_cast<unsigned char>(value[i + 1]);
                if (unit == 0xFFFE || unit == 0xFFFF ||
                    (unit >= 0xFDD0 && unit <= 0xFDEF) ||
                    (unit >= 0xD800 && unit <= 0xDFFF))
                    return std::nullopt;
                append_utf8(out, unit);
            }
            return out;
        }
        default:
            return std::nullopt;
    }
}

bool text_tag(const int tag) {
    return tag == V_ASN1_T61STRING || tag == V_ASN1_PRINTABLESTRING ||
           tag == V_ASN1_UTF8STRING || tag == V_ASN1_IA5STRING ||
           tag == V_ASN1_NUMERICSTRING || tag == V_ASN1_BMPSTRING;
}

constexpr int SEQUENCE = 0x30;
constexpr int SET = 0x31;

/// @brief reads the tag and the length of a DER element, and moves p to its content.
/// @returns false when the element does not end by end.
bool read_header(
    const unsigned char *&p,
    const unsigned char *end,
    int &tag,
    size_t &len
) {
    if (end - p < 2) return false;
    tag = *p++;
    len = *p++;
    if (len & 0x80) {
        const size_t n = len & 0x7F;
        if (n == 0 || n > 4 || std::cmp_less(end - p, n)) return false;
        len = 0;
        for (size_t i = 0; i < n; i++)
            len = len << 8 | *p++;
    }
    return std::cmp_less_equal(len, end - p);
}

/// @returns the whole DER element at p, with its tag and length, and moves p past it,
/// or nothing when the element has another tag or does not end by end.
std::optional<std::string_view>
read_element(const unsigned char *&p, const unsigned char *end, const int want) {
    const unsigned char *start = p;
    int tag = 0;
    size_t len = 0;
    if (!read_header(p, end, tag, len) || tag != want) return std::nullopt;
    p += len;
    return std::string_view(
        reinterpret_cast<const char *>(start),
        static_cast<size_t>(p - start)
    );
}

/// @returns a DER encoded OID as a dotted string.
std::optional<std::string> dotted_oid(const std::string_view der) {
    const auto *p = reinterpret_cast<const unsigned char *>(der.data());
    const Owned<ASN1_OBJECT, ASN1_OBJECT_free> obj(
        d2i_ASN1_OBJECT(nullptr, &p, static_cast<long>(der.size()))
    );
    if (obj == nullptr) {
        ERR_clear_error();
        return std::nullopt;
    }
    std::array<char, 128> dotted{};
    const int n = OBJ_obj2txt(dotted.data(), dotted.size(), obj.get(), 1);
    if (n <= 0 || std::cmp_greater_equal(n, dotted.size())) return std::nullopt;
    return std::string(dotted.data(), n);
}

/// @returns the attributes of a DER encoded name in the order of the encoding, or
/// nothing when the encoding is not valid.
std::optional<std::vector<Attribute>> read_attributes(const std::string_view der) {
    std::vector<Attribute> attrs;
    const auto *p = reinterpret_cast<const unsigned char *>(der.data());
    const unsigned char *end = p + der.size();
    int tag = 0;
    size_t len = 0;
    if (!read_header(p, end, tag, len) || tag != SEQUENCE) return std::nullopt;
    end = p + len;
    while (p < end) {
        if (!read_header(p, end, tag, len) || tag != SET) return std::nullopt;
        const unsigned char *set_end = p + len;
        while (p < set_end) {
            if (!read_header(p, set_end, tag, len) || tag != SEQUENCE)
                return std::nullopt;
            const unsigned char *const attr_end = p + len;
            const auto oid = read_element(p, attr_end, V_ASN1_OBJECT);
            if (!oid) return std::nullopt;
            const unsigned char *const value_start = p;
            if (!read_header(p, attr_end, tag, len)) return std::nullopt;
            auto dotted = dotted_oid(*oid);
            if (!dotted) return std::nullopt;
            Attribute attr{.oid = std::move(*dotted)};
            const std::string_view value(reinterpret_cast<const char *>(p), len);
            auto text = decode_text(tag, value);
            // Go refuses the whole certificate here, and the Core then keeps the bytes
            // of the value when they are UTF-8, such as CN=PLC_01, and leaves the
            // value out when they are not.
            if (!text && text_tag(tag)) {
                p = attr_end;
                if (!strings::valid_utf8(value)) continue;
                text = std::string(value);
            }
            if (text) {
                attr.value = std::move(*text);
            } else {
                attr.text = false;
                attr.value = "#" + hex(std::string_view(
                                       reinterpret_cast<const char *>(value_start),
                                       static_cast<size_t>(attr_end - value_start)
                                   ));
            }
            attrs.push_back(std::move(attr));
            p = attr_end;
        }
    }
    return attrs;
}

/// @brief the attribute types that Go names. Go gathers the values of each type in
/// this order, and keeps only the last value of CN and SERIALNUMBER.
constexpr std::array<std::pair<std::string_view, std::string_view>, 9> NAMED_TYPES = {{
    {"2.5.4.6", "C"},
    {"2.5.4.8", "ST"},
    {"2.5.4.7", "L"},
    {"2.5.4.9", "STREET"},
    {"2.5.4.17", "POSTALCODE"},
    {"2.5.4.10", "O"},
    {"2.5.4.11", "OU"},
    {"2.5.4.3", "CN"},
    {"2.5.4.5", "SERIALNUMBER"},
}};

bool single_valued(const std::string_view name) {
    return name == "CN" || name == "SERIALNUMBER";
}

/// @returns the value with the RFC 2253 escapes that Go adds.
std::string escape(const std::string &value) {
    std::string out;
    out.reserve(value.size());
    for (size_t i = 0; i < value.size(); i++) {
        const char c = value[i];
        const bool escaped = c == ',' || c == '+' || c == '"' || c == '\\' ||
                             c == '<' || c == '>' || c == ';' ||
                             (c == ' ' && (i == 0 || i == value.size() - 1)) ||
                             (c == '#' && i == 0);
        if (escaped) out.push_back('\\');
        out.push_back(c);
    }
    return out;
}

/// @returns the name in the form of Go's pkix.Name.String(), which the Core stores,
/// or nothing when the encoding is not valid.
std::optional<std::string> format_name(const std::string_view der) {
    const auto attrs = read_attributes(der);
    if (!attrs) return std::nullopt;
    using RDN = std::vector<std::pair<std::string, std::string>>;
    std::vector<RDN> rdns;
    for (const auto &attr: *attrs)
        if (std::ranges::none_of(NAMED_TYPES, [&](const auto &t) {
                return t.first == attr.oid;
            }))
            rdns.push_back({{attr.oid, attr.text ? escape(attr.value) : attr.value}});
    for (const auto &[oid, name]: NAMED_TYPES) {
        RDN rdn;
        for (const auto &attr: *attrs)
            if (attr.oid == oid && attr.text)
                rdn.emplace_back(name, escape(attr.value));
        if (rdn.empty()) continue;
        if (single_valued(name)) {
            if (rdn.back().second.empty()) continue;
            rdn = {rdn.back()};
        }
        rdns.push_back(std::move(rdn));
    }
    std::string out;
    for (auto rdn = rdns.rbegin(); rdn != rdns.rend(); ++rdn) {
        if (rdn != rdns.rbegin()) out.push_back(',');
        for (size_t i = 0; i < rdn->size(); i++) {
            if (i > 0) out.push_back('+');
            out += (*rdn)[i].first + "=" + (*rdn)[i].second;
        }
    }
    return out;
}

/// @returns the DER encoding of a name.
std::string_view name_der(const X509_NAME *name) {
    const unsigned char *der = nullptr;
    size_t len = 0;
    if (X509_NAME_get0_der(name, &der, &len) != 1) return {};
    return {reinterpret_cast<const char *>(der), len};
}

/// @brief the parts of a DER certificate that the Core reads when Go refuses the
/// certificate, each as a whole DER element.
struct Parts {
    std::string_view issuer;
    std::string_view subject;
    std::string_view not_before;
    std::string_view not_after;
    std::string_view key;
};

/// @returns a UTCTime or GeneralizedTime element, and moves p past it.
std::optional<std::string_view>
read_time(const unsigned char *&p, const unsigned char *end) {
    if (p < end && *p == V_ASN1_UTCTIME) return read_element(p, end, V_ASN1_UTCTIME);
    return read_element(p, end, V_ASN1_GENERALIZEDTIME);
}

/// @returns the parts of a certificate that OpenSSL refuses, such as for a name that
/// is not valid UTF-8, or nothing when der does not hold them.
std::optional<Parts> read_parts(const std::string_view der) {
    const auto *p = reinterpret_cast<const unsigned char *>(der.data());
    const unsigned char *const end = p + der.size();
    int tag = 0;
    size_t len = 0;
    if (!read_header(p, end, tag, len) || tag != SEQUENCE || p + len != end ||
        !read_header(p, end, tag, len) || tag != SEQUENCE)
        return std::nullopt;
    const unsigned char *const tbs_end = p + len;
    constexpr int VERSION = V_ASN1_CONTEXT_SPECIFIC | V_ASN1_CONSTRUCTED;
    if (p < tbs_end && *p == VERSION && !read_element(p, tbs_end, VERSION))
        return std::nullopt;
    if (!read_element(p, tbs_end, V_ASN1_INTEGER) ||
        !read_element(p, tbs_end, SEQUENCE))
        return std::nullopt;
    const auto issuer = read_element(p, tbs_end, SEQUENCE);
    if (!issuer || !read_header(p, tbs_end, tag, len) || tag != SEQUENCE)
        return std::nullopt;
    const unsigned char *const validity_end = p + len;
    const auto not_before = read_time(p, validity_end);
    const auto not_after = read_time(p, validity_end);
    const auto subject = read_element(p, tbs_end, SEQUENCE);
    const auto key = read_element(p, tbs_end, SEQUENCE);
    if (!not_before || !not_after || !subject || !key) return std::nullopt;
    return Parts{*issuer, *subject, *not_before, *not_after, *key};
}

/// @returns a DER time as a Timestamp, clamped as to_timestamp clamps it.
std::optional<telem::Timestamp> der_timestamp(const std::string_view der) {
    const auto *p = reinterpret_cast<const unsigned char *>(der.data());
    const Owned<ASN1_TIME, ASN1_TIME_free> time(
        d2i_ASN1_TIME(nullptr, &p, static_cast<long>(der.size()))
    );
    if (time == nullptr) return std::nullopt;
    return to_timestamp(time.get());
}

/// @returns the size in bits of a DER public key, or 0 when OpenSSL cannot read it.
size_t der_key_bits(const std::string_view der) {
    const auto *p = reinterpret_cast<const unsigned char *>(der.data());
    const Owned<EVP_PKEY, EVP_PKEY_free> key(
        d2i_PUBKEY(nullptr, &p, static_cast<long>(der.size()))
    );
    return key == nullptr ? 0 : EVP_PKEY_get_bits(key.get());
}

/// @returns the first URI in the subject alternative name, or an empty string.
std::string first_uri(const X509 *crt) {
    const Owned<GENERAL_NAMES, GENERAL_NAMES_free> names(
        static_cast<GENERAL_NAMES *>(
            X509_get_ext_d2i(crt, NID_subject_alt_name, nullptr, nullptr)
        )
    );
    if (names == nullptr) return "";
    for (int i = 0; i < sk_GENERAL_NAME_num(names.get()); i++) {
        const GENERAL_NAME *name = sk_GENERAL_NAME_value(names.get(), i);
        if (name->type != GEN_URI) continue;
        const ASN1_IA5STRING *uri = name->d.uniformResourceIdentifier;
        return {
            reinterpret_cast<const char *>(ASN1_STRING_get0_data(uri)),
            static_cast<size_t>(ASN1_STRING_length(uri))
        };
    }
    return "";
}

/// @returns the DER bytes of the first PEM block in data.
std::optional<std::string> pem_to_der(const std::string_view data) {
    const Owned<BIO, BIO_free_all> bio(
        BIO_new_mem_buf(data.data(), static_cast<int>(data.size()))
    );
    char *name = nullptr;
    char *header = nullptr;
    unsigned char *der = nullptr;
    long len = 0;
    if (PEM_read_bio(bio.get(), &name, &header, &der, &len) != 1) return std::nullopt;
    std::string out(reinterpret_cast<const char *>(der), static_cast<size_t>(len));
    OPENSSL_free(name);
    OPENSSL_free(header);
    OPENSSL_free(der);
    return out;
}

/// @returns the first PEM block of key whose type ends in PRIVATE KEY, so blocks
/// before it, such as EC PARAMETERS or a CERTIFICATE, are skipped as the Core skips
/// them. Returns key itself when it holds no such block.
std::string_view private_key_block(const std::string_view key) {
    constexpr std::string_view BEGIN = "-----BEGIN ";
    constexpr std::string_view DASHES = "-----";
    for (auto start = key.find(BEGIN); start != std::string_view::npos;
         start = key.find(BEGIN, start + 1)) {
        const auto label_start = start + BEGIN.size();
        const auto label_end = key.find(DASHES, label_start);
        if (label_end == std::string_view::npos) break;
        const auto label = key.substr(label_start, label_end - label_start);
        if (!label.ends_with("PRIVATE KEY")) continue;
        const std::string footer = "-----END " + std::string(label) + "-----";
        const auto end = key.find(footer, label_end);
        if (end == std::string_view::npos) break;
        return key.substr(start, end + footer.size() - start);
    }
    return key;
}

/// @brief marks that a decoder asked for a password, and gives it none.
int refuse_password(char *, size_t, size_t *, const OSSL_PARAM[], void *asked) {
    *static_cast<bool *>(asked) = true;
    return 0;
}
}

std::vector<std::string_view> Certificate::pem_blocks(const std::string_view data) {
    std::vector<std::string_view> blocks;
    if (is_der(data)) return blocks;
    for (auto start = data.find(PEM_HEADER); start != std::string_view::npos;
         start = data.find(PEM_HEADER, start)) {
        const auto footer = data.find(PEM_FOOTER, start);
        if (footer == std::string_view::npos) break;
        const auto end = footer + PEM_FOOTER.size();
        blocks.push_back(data.substr(start, end - start));
        start = end;
    }
    return blocks;
}

bool Certificate::is_pem(const std::string_view data) {
    return !is_der(data) && data.contains(PEM_HEADER);
}

std::pair<Certificate, errors::Error> Certificate::parse(const std::string_view data) {
    ERR_clear_error();
    const auto blocks = pem_blocks(data);
    std::string buf(data);
    if (!blocks.empty()) {
        auto der = pem_to_der(blocks.front());
        if (!der)
            return {
                Certificate(),
                errors::Error(
                    INVALID,
                    "Failed to parse certificate: " + openssl_message()
                )
            };
        buf = std::move(*der);
    }
    const auto *start = reinterpret_cast<const unsigned char *>(buf.data());
    const auto *p = start;
    const Owned<X509, X509_free> crt(
        d2i_X509(nullptr, &p, static_cast<long>(buf.size()))
    );
    Certificate cert;
    std::optional<std::string> subject;
    std::optional<std::string> issuer;
    std::optional<telem::Timestamp> valid_from;
    std::optional<telem::Timestamp> valid_to;
    if (crt != nullptr) {
        cert.der_bytes.assign(buf.data(), static_cast<size_t>(p - start));
        subject = format_name(name_der(X509_get_subject_name(crt.get())));
        issuer = format_name(name_der(X509_get_issuer_name(crt.get())));
        valid_from = to_timestamp(X509_get0_notBefore(crt.get()));
        valid_to = to_timestamp(X509_get0_notAfter(crt.get()));
        cert.san_uri = first_uri(crt.get());
        const EVP_PKEY *key = X509_get0_pubkey(crt.get());
        cert.public_key_bits = key == nullptr ? 0 : EVP_PKEY_get_bits(key);
    } else {
        // The Core reads the same parts when Go refuses a certificate.
        const auto reason = openssl_message();
        const auto parts = read_parts(buf);
        if (!parts)
            return {
                Certificate(),
                errors::Error(INVALID, "Failed to parse certificate: " + reason)
            };
        cert.der_bytes = buf;
        subject = format_name(parts->subject);
        issuer = format_name(parts->issuer);
        valid_from = der_timestamp(parts->not_before);
        valid_to = der_timestamp(parts->not_after);
        cert.public_key_bits = der_key_bits(parts->key);
    }
    ERR_clear_error();
    if (!subject || !issuer || !valid_from || !valid_to)
        return {
            Certificate(),
            errors::Error(
                INVALID,
                "Failed to parse certificate: a name or a time is not valid."
            )
        };
    cert.subject_name = std::move(*subject);
    cert.issuer_name = std::move(*issuer);
    cert.valid_from = *valid_from;
    cert.valid_to = *valid_to;
    return {std::move(cert), errors::NIL};
}

std::string Certificate::pem() const {
    const Owned<BIO, BIO_free_all> bio(BIO_new(BIO_s_mem()));
    if (PEM_write_bio(
            bio.get(),
            "CERTIFICATE",
            "",
            reinterpret_cast<const unsigned char *>(this->der_bytes.data()),
            static_cast<long>(this->der_bytes.size())
        ) <= 0)
        return "";
    char *data = nullptr;
    const long len = BIO_get_mem_data(bio.get(), &data);
    return {data, static_cast<size_t>(len)};
}

std::string Certificate::thumbprint() const {
    return hex(this->sha1_hash(), UPPER_HEX);
}

std::string Certificate::sha1() const {
    return hex(this->sha1_hash(), LOWER_HEX);
}

std::string Certificate::sha256() const {
    return hex(digest<32>(this->der_bytes, EVP_sha256()), LOWER_HEX);
}

std::array<unsigned char, 20> Certificate::sha1_hash() const {
    return digest<20>(this->der_bytes, EVP_sha1());
}

bool Certificate::valid_at(const telem::Timestamp time) const {
    return time >= this->valid_from && time <= this->valid_to;
}

errors::Error Certificate::check_key(const std::string &key) const {
    ERR_clear_error();
    const auto parts = read_parts(this->der_bytes);
    if (!parts) return errors::Error(KEY_INVALID, "The certificate is not valid DER.");
    const auto *key_der = reinterpret_cast<const unsigned char *>(parts->key.data());
    const Owned<EVP_PKEY, EVP_PKEY_free> cert_key(
        d2i_PUBKEY(nullptr, &key_der, static_cast<long>(parts->key.size()))
    );
    EVP_PKEY *raw_pkey = nullptr;
    const Owned<OSSL_DECODER_CTX, OSSL_DECODER_CTX_free> decoder(
        OSSL_DECODER_CTX_new_for_pkey(
            &raw_pkey,
            nullptr,
            nullptr,
            nullptr,
            EVP_PKEY_KEYPAIR,
            nullptr,
            nullptr
        )
    );
    if (decoder == nullptr) return errors::Error(KEY_INVALID, openssl_message());
    bool password_asked = false;
    OSSL_DECODER_CTX_set_passphrase_cb(decoder.get(), refuse_password, &password_asked);
    const auto block = private_key_block(key);
    const auto *data = reinterpret_cast<const unsigned char *>(block.data());
    size_t len = block.size();
    const bool decoded = OSSL_DECODER_from_data(decoder.get(), &data, &len) == 1;
    const Owned<EVP_PKEY, EVP_PKEY_free> pkey(raw_pkey);
    if (password_asked) {
        ERR_clear_error();
        return errors::Error(
            KEY_INVALID,
            "The private key needs a password, which is not supported."
        );
    }
    if (!decoded || pkey == nullptr)
        return errors::Error(
            KEY_INVALID,
            "Failed to parse the private key: " + openssl_message()
        );
    const Owned<EVP_PKEY_CTX, EVP_PKEY_CTX_free> ctx(
        EVP_PKEY_CTX_new_from_pkey(nullptr, pkey.get(), nullptr)
    );
    const bool matches = cert_key != nullptr &&
                         EVP_PKEY_eq(cert_key.get(), pkey.get()) == 1 &&
                         ctx != nullptr && EVP_PKEY_pairwise_check(ctx.get()) == 1;
    ERR_clear_error();
    if (!matches)
        return errors::Error(
            KEY_INVALID,
            "The private key does not match the certificate."
        );
    return errors::NIL;
}
}
