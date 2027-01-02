// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <cstddef>
#include <cstdint>
#include <fstream>
#include <functional>
#include <iterator>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "gtest/gtest.h"
// Disable GCC 13 false positive warning in <regex> header (included by httplib.h)
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmaybe-uninitialized"
#endif
#include "httplib.h"
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC diagnostic pop
#endif
#include "openssl/ssl.h"
#include "openssl/tls1.h"
#include "openssl/x509.h"
#include "openssl/x509_vfy.h"

#include "driver/curl/curl.h"
#include "driver/version/version.h"

namespace driver::curl {
namespace {
const std::string CERT_PATH = "driver/http/testutil/test_cert.pem";
const std::string KEY_PATH = "driver/http/testutil/test_key.pem";

/// @brief what a client offers in the first message of a TLS handshake.
struct Hello {
    std::vector<std::uint16_t> versions;
    std::vector<std::uint16_t> groups;
};

/// @returns the 16-bit values of the extension type of a ClientHello, which follow a
/// length of length_size bytes.
std::vector<std::uint16_t>
read_extension(SSL *ssl, const unsigned int type, const std::size_t length_size) {
    const unsigned char *data = nullptr;
    std::size_t size = 0;
    if (SSL_client_hello_get0_ext(ssl, type, &data, &size) != 1) return {};
    std::vector<std::uint16_t> values;
    for (std::size_t i = length_size; i + 1 < size; i += 2)
        values.push_back(static_cast<std::uint16_t>(data[i] << 8 | data[i + 1]));
    return values;
}

/// @brief a TLS server that records the hello of its last client.
class HelloServer {
    httplib::SSLServer server{CERT_PATH.c_str(), KEY_PATH.c_str()};
    std::mutex mu;
    Hello last;
    int port = 0;
    std::thread thread;

    static int on_hello(SSL *ssl, int *, void *arg) {
        auto *self = static_cast<HelloServer *>(arg);
        const std::scoped_lock lock(self->mu);
        self->last = {
            .versions = read_extension(ssl, TLSEXT_TYPE_supported_versions, 1),
            .groups = read_extension(ssl, TLSEXT_TYPE_supported_groups, 2),
        };
        return SSL_CLIENT_HELLO_SUCCESS;
    }

public:
    HelloServer() {
        SSL_CTX_set_client_hello_cb(
            static_cast<SSL_CTX *>(this->server.tls_context()),
            on_hello,
            this
        );
        this->server.Get("/", [](const httplib::Request &, httplib::Response &res) {
            res.set_content("ok", "text/plain");
        });
        this->port = this->server.bind_to_any_port("127.0.0.1");
        this->thread = std::thread([this] { this->server.listen_after_bind(); });
        this->server.wait_until_ready();
    }

    ~HelloServer() {
        this->server.stop();
        this->thread.join();
    }

    HelloServer(const HelloServer &) = delete;
    HelloServer &operator=(const HelloServer &) = delete;

    [[nodiscard]] std::string url() const {
        return "https://" + authority("127.0.0.1", this->port) + "/";
    }

    [[nodiscard]] Hello hello() {
        const std::scoped_lock lock(this->mu);
        return this->last;
    }
};

using Certificate = std::shared_ptr<X509>;
using Inspect = std::function<void(X509_STORE *)>;

/// @brief connects with tls to a server that presents the certificate of CERT_PATH.
/// Calls inspect with the certificates that the connection trusts.
CURLcode connect(const TLSConfig &tls, const Inspect &inspect) {
    HelloServer server;
    init();
    CURL *handle = curl_easy_init();
    const auto url = server.url();
    const curl_ssl_ctx_callback callback = [](CURL *, void *ctx, void *arg) {
        const auto &fn = *static_cast<const Inspect *>(arg);
        fn(SSL_CTX_get_cert_store(static_cast<SSL_CTX *>(ctx)));
        return CURLE_OK;
    };
    curl_easy_setopt(handle, CURLOPT_URL, url.c_str());
    curl_easy_setopt(handle, CURLOPT_NOBODY, 1L);
    curl_easy_setopt(handle, CURLOPT_NOPROXY, "*");
    curl_easy_setopt(handle, CURLOPT_SSL_CTX_FUNCTION, callback);
    curl_easy_setopt(handle, CURLOPT_SSL_CTX_DATA, &inspect);
    set_tls(handle, tls);
    const auto code = curl_easy_perform(handle);
    curl_easy_cleanup(handle);
    return code;
}

/// @returns the certificates that a connection trusts with no certificate authority.
std::vector<Certificate> system_roots() {
    std::vector<Certificate> roots;
    connect({}, [&](X509_STORE *store) {
        auto *certs = X509_STORE_get1_all_certs(store);
        for (int i = 0; i < sk_X509_num(certs); i++) {
            auto *cert = sk_X509_value(certs, i);
            X509_up_ref(cert);
            roots.emplace_back(cert, X509_free);
        }
        sk_X509_pop_free(certs, X509_free);
    });
    return roots;
}

/// @returns whether store trusts cert. It also searches the folders of store, which
/// X509_STORE_get1_all_certs leaves out.
bool trusts(X509_STORE *store, const Certificate &cert) {
    const std::unique_ptr<X509_STORE_CTX, decltype(&X509_STORE_CTX_free)> ctx(
        X509_STORE_CTX_new(),
        X509_STORE_CTX_free
    );
    X509_STORE_CTX_init(ctx.get(), store, nullptr, nullptr);
    const std::unique_ptr<X509_OBJECT, decltype(&X509_OBJECT_free)> found(
        X509_STORE_CTX_get_obj_by_subject(
            ctx.get(),
            X509_LU_X509,
            X509_get_subject_name(cert.get())
        ),
        X509_OBJECT_free
    );
    return found != nullptr;
}
}

/// @brief it should offer TLS 1.2 and 1.3 and the default key exchange groups of
/// OpenSSL 3.5.
TEST(SetTLS, OffersDefaultVersionsAndGroups) {
    init();
    HelloServer server;
    CURL *handle = curl_easy_init();
    ASSERT_NE(handle, nullptr);
    const auto url = server.url();
    curl_easy_setopt(handle, CURLOPT_URL, url.c_str());
    curl_easy_setopt(handle, CURLOPT_NOBODY, 1L);
    curl_easy_setopt(handle, CURLOPT_NOPROXY, "*");
    set_tls(handle, {.verification_disabled = true});
    const auto code = curl_easy_perform(handle);
    curl_easy_cleanup(handle);
    ASSERT_EQ(code, CURLE_OK) << curl_easy_strerror(code);
    const auto hello = server.hello();
    EXPECT_EQ(
        hello.versions,
        (std::vector<std::uint16_t>{TLS1_3_VERSION, TLS1_2_VERSION})
    );
    EXPECT_EQ(
        hello.groups,
        (std::vector<std::uint16_t>{
            0x11EC, // X25519MLKEM768
            0x001D, // X25519
            0x0017, // P-256
            0x001E, // X448
            0x0018, // P-384
            0x0019, // P-521
            0x0100, // ffdhe2048
            0x0101, // ffdhe3072
        })
    );
}

/// @brief it should trust none of the system roots when the user gives a certificate
/// authority.
TEST(SetTLS, TrustsOnlyCertificateAuthority) {
    const auto roots = system_roots();
    if (roots.empty()) GTEST_SKIP() << "curl has no system roots on this platform";
    std::ifstream file(CERT_PATH);
    const std::string pem{
        std::istreambuf_iterator<char>(file),
        std::istreambuf_iterator<char>()
    };
    std::size_t trusted = 0;
    const auto code = connect({.certificate_authority = pem}, [&](X509_STORE *store) {
        for (const auto &root: roots)
            if (trusts(store, root)) trusted++;
    });
    EXPECT_EQ(code, CURLE_OK) << curl_easy_strerror(code);
    EXPECT_EQ(trusted, 0U) << "of " << roots.size() << " system roots";
}

/// @brief it should join a host and a port, and leave out an absent port.
TEST(Authority, JoinsHostAndPort) {
    EXPECT_EQ(authority("example.com", 8080), "example.com:8080");
    EXPECT_EQ(authority("10.0.0.5", std::nullopt), "10.0.0.5");
}

/// @brief it should put an IPv6 host in brackets once.
TEST(Authority, BracketsIPv6Host) {
    EXPECT_EQ(authority("::1", 9000), "[::1]:9000");
    EXPECT_EQ(authority("[::1]", 9000), "[::1]:9000");
    EXPECT_EQ(authority("fe80::1", std::nullopt), "[fe80::1]");
}

/// @brief it should join the name and the value of a header with a colon.
TEST(Header, JoinsNameAndValue) {
    EXPECT_EQ(header("Sec-WebSocket-Protocol", "v1"), "Sec-WebSocket-Protocol: v1");
}

/// @brief it should end a header with an empty value in a semicolon, so curl sends it.
TEST(Header, EndsEmptyValueInSemicolon) {
    EXPECT_EQ(header("X-Empty", ""), "X-Empty;");
}

/// @brief it should encode a space, which curl refuses in a URL.
TEST(EncodePath, EncodesSpace) {
    EXPECT_EQ(encode_path("/live feed"), "/live%20feed");
}

/// @brief it should encode '?' and '#', so that neither starts a query or a fragment.
TEST(EncodePath, EncodesQueryAndFragmentMarks) {
    EXPECT_EQ(encode_path("/a?b"), "/a%3Fb");
    EXPECT_EQ(encode_path("/a#b"), "/a%23b");
}

/// @brief it should keep a valid escape in either case, so that it does not encode a
/// path twice.
TEST(EncodePath, KeepsEscapes) {
    EXPECT_EQ(encode_path("/a%20b"), "/a%20b");
    EXPECT_EQ(encode_path("/a%2fb%3F"), "/a%2fb%3F");
    EXPECT_EQ(encode_path(encode_path("/live feed")), "/live%20feed");
}

/// @brief it should encode a '%' that starts no escape, so that it reaches the server
/// as a '%'.
TEST(EncodePath, EncodesLonePercent) {
    EXPECT_EQ(encode_path("/100%"), "/100%25");
    EXPECT_EQ(encode_path("/a%2"), "/a%252");
    EXPECT_EQ(encode_path("/a%zz"), "/a%25zz");
}

/// @brief it should encode each UTF-8 byte of a non-ASCII character.
TEST(EncodePath, EncodesNonASCII) {
    EXPECT_EQ(encode_path("/caf\xC3\xA9"), "/caf%C3%A9");
}

/// @brief it should encode a control byte and each byte that RFC 3986 bars from a
/// path.
TEST(EncodePath, EncodesBarredBytes) {
    EXPECT_EQ(encode_path("/a\tb"), "/a%09b");
    EXPECT_EQ(encode_path("/\"<>[\\]^`{|}"), "/%22%3C%3E%5B%5C%5D%5E%60%7B%7C%7D");
}

/// @brief it should keep '/', the unreserved marks, the sub-delimiters, ':', and '@'.
TEST(EncodePath, KeepsPathCharacters) {
    EXPECT_EQ(encode_path("/a/b//c/"), "/a/b//c/");
    EXPECT_EQ(encode_path("/Az09-._~!$&'()*+,;=:@"), "/Az09-._~!$&'()*+,;=:@");
    EXPECT_EQ(encode_path(""), "");
}

/// @brief it should encode '/', so a value stays one segment.
TEST(EncodeSegment, EncodesSlash) {
    EXPECT_EQ(encode_segment("a/b"), "a%2Fb");
}

/// @brief it should encode every '%', so a value that looks like an escape reaches the
/// server as written.
TEST(EncodeSegment, EncodesEachPercent) {
    EXPECT_EQ(encode_segment("a%20b"), "a%2520b");
    EXPECT_EQ(encode_segment("100%"), "100%25");
}

/// @brief it should encode a space, '?', '#', braces, and each UTF-8 byte.
TEST(EncodeSegment, EncodesBarredBytes) {
    EXPECT_EQ(encode_segment("a b?c#d{e}"), "a%20b%3Fc%23d%7Be%7D");
    EXPECT_EQ(encode_segment("caf\xC3\xA9"), "caf%C3%A9");
}

/// @brief it should keep letters, digits, the unreserved marks, the sub-delimiters,
/// ':', and '@'.
TEST(EncodeSegment, KeepsSegmentCharacters) {
    EXPECT_EQ(encode_segment("Az09-._~!$&'()*+,;=:@"), "Az09-._~!$&'()*+,;=:@");
    EXPECT_EQ(encode_segment(""), "");
}

/// @brief it should give a segment that encode_path keeps as it is.
TEST(EncodeSegment, SurvivesEncodePath) {
    const auto segment = encode_segment("a/b c%d");
    EXPECT_EQ(encode_path(segment), segment);
}

/// @brief it should name the Driver and its version.
TEST(UserAgent, NamesDriverAndVersion) {
    EXPECT_EQ(user_agent(), std::string("synnax-driver/") + version::get());
}
}
