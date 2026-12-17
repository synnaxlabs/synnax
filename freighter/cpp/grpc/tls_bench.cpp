// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstdint>
#include <stdexcept>
#include <vector>

#include "benchmark/benchmark.h"

#include "openssl/bio.h"
#include "openssl/evp.h"
#include "openssl/ssl.h"
#include "openssl/x509.h"

namespace {
void check(const bool ok, const char *what) {
    if (!ok) throw std::runtime_error(what);
}

/// @brief makes a P-384 key and a certificate that signs itself with it.
std::pair<EVP_PKEY *, X509 *> make_cert() {
    EVP_PKEY_CTX *kctx = EVP_PKEY_CTX_new_id(EVP_PKEY_EC, nullptr);
    check(kctx != nullptr, "key context");
    check(EVP_PKEY_keygen_init(kctx) == 1, "keygen init");
    check(EVP_PKEY_CTX_set_ec_paramgen_curve_nid(kctx, NID_secp384r1) == 1, "curve");
    EVP_PKEY *key = nullptr;
    check(EVP_PKEY_keygen(kctx, &key) == 1, "keygen");
    EVP_PKEY_CTX_free(kctx);
    X509 *cert = X509_new();
    check(X509_set_version(cert, 2) == 1, "version");
    ASN1_INTEGER_set(X509_get_serialNumber(cert), 1);
    X509_gmtime_adj(X509_getm_notBefore(cert), 0);
    X509_gmtime_adj(X509_getm_notAfter(cert), 86400);
    X509_NAME *name = X509_get_subject_name(cert);
    const auto *cn = reinterpret_cast<const unsigned char *>("localhost");
    X509_NAME_add_entry_by_txt(name, "CN", MBSTRING_ASC, cn, -1, -1, 0);
    check(X509_set_issuer_name(cert, name) == 1, "issuer");
    check(X509_set_pubkey(cert, key) == 1, "public key");
    check(X509_sign(cert, key, EVP_sha384()) > 0, "sign");
    return {key, cert};
}

/// @brief a TLS 1.3 client and server that offer only ML-KEM-1024. The client trusts
/// the server's certificate and offers no tickets, so each handshake is a full one.
struct Pair {
    SSL_CTX *server;
    SSL_CTX *client;

    Pair() {
        auto [key, cert] = make_cert();
        this->server = SSL_CTX_new(TLS_method());
        this->client = SSL_CTX_new(TLS_method());
        for (SSL_CTX *ctx: {this->server, this->client}) {
            check(SSL_CTX_set_min_proto_version(ctx, TLS1_3_VERSION) == 1, "min");
            check(SSL_CTX_set1_groups_list(ctx, "MLKEM1024") == 1, "groups");
            SSL_CTX_set_options(ctx, SSL_OP_NO_TICKET);
        }
        check(SSL_CTX_use_certificate(this->server, cert) == 1, "certificate");
        check(SSL_CTX_use_PrivateKey(this->server, key) == 1, "private key");
        X509_STORE_add_cert(SSL_CTX_get_cert_store(this->client), cert);
        SSL_CTX_set_verify(this->client, SSL_VERIFY_PEER, nullptr);
        X509_free(cert);
        EVP_PKEY_free(key);
    }

    ~Pair() {
        SSL_CTX_free(this->server);
        SSL_CTX_free(this->client);
    }

    /// @brief runs one handshake over a pair of memory buffers.
    void handshake() const {
        SSL *s = SSL_new(this->server);
        SSL *c = SSL_new(this->client);
        BIO *sb = nullptr;
        BIO *cb = nullptr;
        check(BIO_new_bio_pair(&sb, 0, &cb, 0) == 1, "bio pair");
        SSL_set_bio(s, sb, sb);
        SSL_set_bio(c, cb, cb);
        SSL_set_accept_state(s);
        SSL_set_connect_state(c);
        bool s_done = false;
        bool c_done = false;
        while (!s_done || !c_done) {
            if (!c_done) {
                const int r = SSL_do_handshake(c);
                if (r == 1)
                    c_done = true;
                else
                    check(SSL_get_error(c, r) == SSL_ERROR_WANT_READ, "client");
            }
            if (!s_done) {
                const int r = SSL_do_handshake(s);
                if (r == 1)
                    s_done = true;
                else
                    check(SSL_get_error(s, r) == SSL_ERROR_WANT_READ, "server");
            }
        }
        SSL_free(s);
        SSL_free(c);
    }
};

void BM_Handshake_MLKEM1024_P384(benchmark::State &state) {
    const Pair pair;
    for (auto _: state)
        pair.handshake();
}
BENCHMARK(BM_Handshake_MLKEM1024_P384)->Unit(benchmark::kMicrosecond);

/// @brief seals one message per iteration with a fresh nonce, as TLS seals a record.
void BM_AES256GCM_Seal(benchmark::State &state) {
    const auto size = static_cast<std::size_t>(state.range(0));
    const std::vector<std::uint8_t> key(32, 1);
    std::vector<std::uint8_t> iv(12, 2);
    const std::vector<std::uint8_t> in(size, 3);
    std::vector<std::uint8_t> out(size + 16);
    std::uint8_t tag[16];
    EVP_CIPHER_CTX *ctx = EVP_CIPHER_CTX_new();
    check(
        EVP_EncryptInit_ex(ctx, EVP_aes_256_gcm(), nullptr, key.data(), nullptr) == 1,
        "init"
    );
    std::uint64_t seq = 0;
    for (auto _: state) {
        iv[11] = static_cast<std::uint8_t>(++seq);
        int n = 0;
        int f = 0;
        EVP_EncryptInit_ex(ctx, nullptr, nullptr, nullptr, iv.data());
        EVP_EncryptUpdate(ctx, out.data(), &n, in.data(), static_cast<int>(size));
        EVP_EncryptFinal_ex(ctx, out.data() + n, &f);
        EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_GET_TAG, 16, tag);
        benchmark::DoNotOptimize(tag);
    }
    EVP_CIPHER_CTX_free(ctx);
    state.SetBytesProcessed(static_cast<int64_t>(state.iterations() * size));
}
BENCHMARK(BM_AES256GCM_Seal)->Arg(16 * 1024)->Arg(256);
}
