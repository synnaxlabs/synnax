// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>

#include "gtest/gtest.h"

#include "x/cpp/x509/testutil/testutil.h"

#include "openssl/asn1.h"
#include "openssl/bio.h"
#include "openssl/evp.h"
#include "openssl/objects.h"
#include "openssl/pem.h"
#include "openssl/x509.h"
#include "openssl/x509v3.h"

namespace x::x509::testutil {
namespace {
/// @brief adds the extension that config describes, in the form of openssl.cnf.
void add_extension(X509 *crt, const int nid, const std::string &config) {
    X509V3_CTX ctx;
    X509V3_set_ctx_nodb(&ctx);
    X509V3_set_ctx(&ctx, crt, crt, nullptr, nullptr, 0);
    X509_EXTENSION *ext = X509V3_EXT_conf_nid(nullptr, &ctx, nid, config.c_str());
    ASSERT_NE(ext, nullptr) << config;
    ASSERT_EQ(X509_add_ext(crt, ext, -1), 1);
    X509_EXTENSION_free(ext);
}
}

std::string create_der_holding(
    const std::string &key,
    const std::string &uri,
    const std::string &pem
) {
    BIO *bio = BIO_new_mem_buf(key.data(), static_cast<int>(key.size()));
    EVP_PKEY *pk = PEM_read_bio_PrivateKey(bio, nullptr, nullptr, nullptr);
    BIO_free(bio);
    X509 *crt = X509_new();
    ASN1_OBJECT *unknown = OBJ_txt2obj("1.2.3.4", 1);
    ASN1_OCTET_STRING *value = ASN1_OCTET_STRING_new();
    std::string der;
    [&] {
        ASSERT_NE(pk, nullptr);
        ASSERT_EQ(X509_set_version(crt, X509_VERSION_3), 1);
        ASSERT_EQ(ASN1_INTEGER_set(X509_get_serialNumber(crt), 1), 1);
        X509_NAME *name = X509_get_subject_name(crt);
        ASSERT_EQ(
            X509_NAME_add_entry_by_txt(
                name,
                "CN",
                MBSTRING_ASC,
                reinterpret_cast<const unsigned char *>("Holder"),
                -1,
                -1,
                0
            ),
            1
        );
        ASSERT_EQ(X509_set_issuer_name(crt, name), 1);
        ASSERT_EQ(
            ASN1_TIME_set_string_X509(X509_getm_notBefore(crt), "20260101000000Z"),
            1
        );
        ASSERT_EQ(
            ASN1_TIME_set_string_X509(X509_getm_notAfter(crt), "21251231235959Z"),
            1
        );
        ASSERT_EQ(X509_set_pubkey(crt, pk), 1);
        add_extension(crt, NID_basic_constraints, "CA:FALSE");
        add_extension(
            crt,
            NID_key_usage,
            "digitalSignature,nonRepudiation,keyEncipherment,dataEncipherment"
        );
        add_extension(crt, NID_ext_key_usage, "serverAuth,clientAuth");
        add_extension(crt, NID_subject_alt_name, "URI:" + uri);
        ASSERT_EQ(
            ASN1_OCTET_STRING_set(
                value,
                reinterpret_cast<const unsigned char *>(pem.data()),
                static_cast<int>(pem.size())
            ),
            1
        );
        X509_EXTENSION *ext = X509_EXTENSION_create_by_OBJ(nullptr, unknown, 0, value);
        ASSERT_NE(ext, nullptr);
        const int added = X509_add_ext(crt, ext, -1);
        X509_EXTENSION_free(ext);
        ASSERT_EQ(added, 1);
        ASSERT_GT(X509_sign(crt, pk, EVP_sha256()), 0);
        unsigned char *out = nullptr;
        const int len = i2d_X509(crt, &out);
        ASSERT_GT(len, 0);
        der.assign(reinterpret_cast<const char *>(out), len);
        OPENSSL_free(out);
    }();
    ASN1_OCTET_STRING_free(value);
    ASN1_OBJECT_free(unknown);
    X509_free(crt);
    EVP_PKEY_free(pk);
    return der;
}

std::string create_printable_named(
    const std::string &cert,
    const std::string &key,
    const std::string &common_name
) {
    BIO *cert_bio = BIO_new_mem_buf(cert.data(), static_cast<int>(cert.size()));
    X509 *crt = PEM_read_bio_X509(cert_bio, nullptr, nullptr, nullptr);
    BIO_free(cert_bio);
    BIO *key_bio = BIO_new_mem_buf(key.data(), static_cast<int>(key.size()));
    EVP_PKEY *pk = PEM_read_bio_PrivateKey(key_bio, nullptr, nullptr, nullptr);
    BIO_free(key_bio);
    X509_NAME *name = X509_NAME_new();
    BIO *out = BIO_new(BIO_s_mem());
    std::string pem;
    [&] {
        ASSERT_NE(crt, nullptr);
        ASSERT_NE(pk, nullptr);
        ASSERT_EQ(
            X509_NAME_add_entry_by_txt(
                name,
                "CN",
                V_ASN1_PRINTABLESTRING,
                reinterpret_cast<const unsigned char *>(common_name.c_str()),
                -1,
                -1,
                0
            ),
            1
        );
        ASSERT_EQ(X509_set_subject_name(crt, name), 1);
        ASSERT_EQ(X509_set_issuer_name(crt, name), 1);
        ASSERT_GT(X509_sign(crt, pk, EVP_sha256()), 0);
        ASSERT_EQ(PEM_write_bio_X509(out, crt), 1);
        char *data = nullptr;
        const long len = BIO_get_mem_data(out, &data);
        pem.assign(data, static_cast<size_t>(len));
    }();
    BIO_free(out);
    X509_NAME_free(name);
    EVP_PKEY_free(pk);
    X509_free(crt);
    return pem;
}
}
