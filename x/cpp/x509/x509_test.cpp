// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <string>
#include <utility>

#include "gtest/gtest.h"

#include "x/cpp/telem/telem.h"
#include "x/cpp/testutil/testutil.h"
#include "x/cpp/x509/testutil/testutil.h"
#include "x/cpp/x509/x509.h"

namespace x::x509 {
namespace {
/// @brief a certificate whose subject holds a NumericString.
const std::string CERT_NUMERIC = R"(-----BEGIN CERTIFICATE-----
MIIBSjCB8aADAgECAgEIMAoGCCqGSM49BAMCMC8xEDAOBgNVBAMTB251bWVyaWMx
DTALBgNVBAUSBDQyIDcxDDAKBgMqAwgSAzEyMzAeFw0yNjAxMDEwMDAwMDBaFw0y
NzAxMDEwMDAwMDBaMC8xEDAOBgNVBAMTB251bWVyaWMxDTALBgNVBAUSBDQyIDcx
DDAKBgMqAwgSAzEyMzBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABLw4lkTtJ/T4
PO71liCaQg46+tafvX0aW2cviMj+52AwyzDyCnTygLgGh5Q76IMApJk/WSpERDYA
lsmhwz1QY9kwCgYIKoZIzj0EAwIDSAAwRQIgCEN+/A/qTvEOW1/LsgB3i1rmb2BJ
hhkSnCbERKf/xM8CIQDFBenaYI7T9bTTfwDAo6a/4katmokiJn5czkoG/d7M6Q==
-----END CERTIFICATE-----
)";

/// @brief a self-signed RSA-2048 certificate for CN=rsa, valid from 2026 to 2036.
const std::string CERT_RSA = R"(-----BEGIN CERTIFICATE-----
MIIC3DCCAcSgAwIBAgIUJRY+bG4FzdPD01RKRSlIwheCiTUwDQYJKoZIhvcNAQEL
BQAwDjEMMAoGA1UEAwwDcnNhMB4XDTI2MDEwMTAwMDAwMFoXDTM2MDEwMTAwMDAw
MFowDjEMMAoGA1UEAwwDcnNhMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKC
AQEAqnFyiFn5TCLCs4SFa8RDrD0f9rc0Rj1NGpOoliut8bQI7q7iNxVdZl+cYEsX
cjbeB1iTMIrWIPT+S9+br0s8eU8oMDBzExfG/6Irsn63SQ01rTEiascNa0L2HB42
vwPBesXRKf4fM5qOy71ZDHlS4lOp4tzDSB9L1U/y2w0TtQISVqlneB0YHOi7iSOb
HWdND8UsitfIk+d1unE/PztoqYH5OscNmk5hSOr6Ysr4i90n8Q5wtfJmWu3hY93G
wIKjaJ7IFuWNXhMZqZZ6Qa61KhNx+DaaJItjb1tNr4PayRJsbJ+75fDNR9NJ+nll
IUAf17vaoDeMZbsqEL7/oRKT3QIDAQABozIwMDAdBgNVHQ4EFgQUQc7dcDgOeOJ5
EG6tD57kAOdH/3UwDwYDVR0TAQH/BAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEA
EQve5bzsOZVifrUUPCpemiiFDFvcqqLZ9Bl88Win3VWw8o58uaK2YMqDqKlLl6yf
E5C6Nozks5JtzX4LmKyp7OTUXQDLa+oUdjO1KRVadBLf/cdVnvAe95CJ+X7tjsGa
+jq7KlQVZa9Nehh2DLQBOVMoyObYWMVvmZWSvYxKLoJLGKyEfnBqdDSE59lIQYAN
ipm5d2Zj24KwgsOMyVAltVA0huJI51PvizfsTlxW5BWPg659BCcDJoDX0n+nNMN1
kjFccRkQPWjP9sT5PBr90udoMUoeKIPljD/plR2thJC1kjuRxjG0E7i4M1oQYlM7
+l5Thc22sc1+j1WO7jBFMA==
-----END CERTIFICATE-----
)";

/// @brief the private key of CERT_RSA.
const std::string KEY_RSA = R"(-----BEGIN PRIVATE KEY-----
MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQCqcXKIWflMIsKz
hIVrxEOsPR/2tzRGPU0ak6iWK63xtAjuruI3FV1mX5xgSxdyNt4HWJMwitYg9P5L
35uvSzx5TygwMHMTF8b/oiuyfrdJDTWtMSJqxw1rQvYcHja/A8F6xdEp/h8zmo7L
vVkMeVLiU6ni3MNIH0vVT/LbDRO1AhJWqWd4HRgc6LuJI5sdZ00PxSyK18iT53W6
cT8/O2ipgfk6xw2aTmFI6vpiyviL3SfxDnC18mZa7eFj3cbAgqNonsgW5Y1eExmp
lnpBrrUqE3H4Npoki2NvW02vg9rJEmxsn7vl8M1H00n6eWUhQB/Xu9qgN4xluyoQ
vv+hEpPdAgMBAAECggEAB8aPKnTevUA+UHRBcsFZMpiQE1axfGoIt3RFb6LK5Hwj
IC7VER0MNFxn3n8hsOTOsj6yaeq1JBT1+PFYwXsVy8iQFWRQcgfwQyWoOq3MBmAj
TIuX5CknWpC+eFmEg9uHAYClLylxtCf4tbpYpdhvFVyQ8B5dv+koy311n23asho0
xmar76FdPpJYq6h5tYj0YG7Z8pRAvTgC+t8rSf0ZdAP3yafuJiPvyPLvrabJSYwu
lZcEQ5HQxw0hfu0A9HaZR7Fq6UIJBCdcnN3qbflnMSSzFY99QZgcdZJ90dGUL4S5
8MMT8T2W8PdS5aj6YiM13dTylIyt2/ddburuNcKuQQKBgQDh061lmV+D2a8Nnhy0
gP5Whri7fRG4xegM4QfPd0/SkQHBrA7CaQlWQHd7KAc8T5nW++/n7qSFP2P5iJUA
0coNVJ1jOZN/Tocx4QTugOmM6VmMoebAZ0BV1s86aabD9Wj+X+aMdowJKPGjhHDG
fk8RAxTp38ySPDPmKftOFLw7sQKBgQDBN2QhzJ0jYXxcLjrKw9fasPs/+KQ63h3O
bU6Ja6b/XqSBH72RWNroz2XUOK/byP1IAOsRwv/CldXb7sxR1k4OoShV7Ncb5gmj
pB2i6k/1FpdRfinvQh3bHyctFnqsC3ZXXmhUai0lYG4Rpasuu4iUIJDHoF9DVT8D
7tD0U9Wh7QKBgFpWnJH9Nfl/1ohjDOakh5pDkJjoInPBL+AfEUnMV/FLMuGwG8Nn
02Veqq1oyOQ2j7sx07n7fHMVdb/4BGtsgSCuDbwI51lRJ8IrWxayGTvWiY05ox6q
71CnewTKCP1xKgxAfvEH52MuruOT8q1lD+olSnN4pNSHItfbSX3ly5sxAoGBAL01
sxbuOsuVAaV7mBNMKat9OO3yXVFQhjvKCujDxSu60LmqDYeyTd1CjGOAh6Zhcrb6
PziLjs5M0LqpZOiXRqVI6CkM37HwWWwooOUTM+28i75AIGyugHI+VazvoH2uU9tH
Fj/kIgXCIsehRrti5mK4aU80G1XiuuztBy7ckg4ZAoGACAuphhI1qNcnVp85S394
9U64JVj4lVh3pk56O0JOlbnig8k3Kq6tyybavlXEIz/uQwJD2Yo3O7ctnVCYMKnW
jVmp2dy83kcJTeJumsGn3l1D+xXWeYAgb7Di+UiAMaMeynGl+tWnECPFYlVs6sC8
724zObEdzU+xl7yzNOy1QcA=
-----END PRIVATE KEY-----
)";

/// @brief an RSA-2048 private key that does not match CERT_RSA.
const std::string KEY_RSA_OTHER = R"(-----BEGIN PRIVATE KEY-----
MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQDjSoqHrVFIY5CZ
0xYmlbNcH1pgZViDrf9P8uiE/goSy4VtLV27d+0BkYnRz9yh/VGn5/LarhJFa8lF
PcFdWfJXZCYqwgH4sTvcdSWHSWDWcU/SR82H4TG3A8Z/rNUu/Ufa1TOjKtOwdYak
MvSho+S7CtLw0aq1znbUW++us3oxt/3rA9VmgSoBdEsltJRbdeIFH+alHWXMlA9i
OiYzFGmJIufVZP0PrRGDje0K/FqGlRmWI0Bxbitx+bCtSVy84HtZtnGX02OaXa3c
1Tlp3ST0xCOv3IJG9R/HgQxT+vSyrJZVcdJDtPR4URmcadamKyZgoll/35ICI6fa
t4A0/HnrAgMBAAECggEAKx6ME1tFDVeeKiCKlj1WLobgLWNsnGaZBgDOLdTH8nLb
2C+AFb2Vn/ONUtl9QNn+8LynLOdTHgppv5IMqfoTaJLeTsRJfXWaJqOuv/Cix2vt
ubXXfwyw0siLktMmCmkQhapmxnCsglB5f5MPJ88g6H8QL5GHMkB9+KGMYfc4mk+y
30NrR5l4DgJBFCOuty/uCI9LZhoxLWZZQBzrKIRg/LAxBTseWXyQ5TfZAYST/qlf
HnAthPgcOyWo0i8EShjs9/i2luWJZ5+tYiAJ9ZkQ6zAe9f1kM8e7kQDq+twj0Qt2
u6krrgy/19HmB64fGgjcu3cYXePFmGFQT4qoKIh/OQKBgQD9qi7xYI/JwY+ltD23
0FyA4c5U5yEA14+svLMnBmnk8hgt8+icdpKjr0Ox9zsR1WkL0lothlTHBTLtLtJ1
1mGPmW2d9d0ZQM+lR5Otg9UpTRqJezfKddu6loqubL0EhtHbD5+FHPIycgjaLAjs
2YhIU5IvIN3qh+OYcsjCrydxhQKBgQDlYjPc5ghxvdaKQX5hRYLRcsUk1N7Hl+WM
VSOZ/AVFFoNe/HoZtqw4tedkdM5T42ewH6yT5LQFlJRxAyGrL5uU0hoIqS/LCUq5
NhQkmquARbFXXfYGgndHu1xfLzkwPqXMXDSH7q8zA0LA1maUgseAoDSX5D5tTn9h
xTpqhORgrwKBgQDX3GzaJ4v06uys3DbxJzSw0HdfNNiW+Nlg66ug+ApBM+tzn25B
R33+IPWAip0PzgX4c2cd+oRGYJw3znJ2qJqZMr1fgIxIIykQw1pefCN3ZA/DEsIl
XipAHD+jsxEeuwP2YNMk2b8ZQoVZ88McmvkoY0WxKUzvefgqEPPbCGaOaQKBgFPH
Cioj2fGw5CqawQ3F1YGp6VcKaFN9ptkaP2Z+JW6WSmTm0bGShlQwG9MU1kbNR5GL
//wEC7v+CDk+a42aVbiFA/0lzc7aFfCPT8wOsZSn352JM9Is1GPeil45YSm9t9Br
3MPI6TQ4fKjxpYWYPkU8Pfk745EImn2bCzrcTo0BAoGBAO9yl6frCE7NxsK3EydG
bVoIK6i0Agz2cWVhDCqX8unBYrnGGb7kv6LALU/pJVqh+m9aAUK8HUWahccuzIBG
llN4dpzgFXFKoRtH+hlPGZVCIFPiVpI3BvTzmWrkQ1P6jMjBprloTGu8I7r2h+fc
wqW8d69hkGKmKYxUSJlAiL5B
-----END PRIVATE KEY-----
)";

/// @brief testutil::KEY, encrypted with the password "secret".
const std::string KEY_ENCRYPTED = R"(-----BEGIN ENCRYPTED PRIVATE KEY-----
MIHsMFcGCSqGSIb3DQEFDTBKMCkGCSqGSIb3DQEFDDAcBAh6l9s/jp0Z5gICCAAw
DAYIKoZIhvcNAgkFADAdBglghkgBZQMEASoEEP2M3vyz3Hi4XlI+UqITcUsEgZB5
lyPw9zMGjJnpBDMo1aXLYNGlwrACsW44yY+5IMROKxsPmaDaULzSOGhMmAofxLzU
FtePTAVFQPeF2toKSLj7zSFXPdbbXWQfMa3nga+GT6pnxlpBPMrEULsLS0koxnSM
82GxB6ZfywcF6CI1VMiwwclNfaBB2Blw08vyLlWq9o4U4o4guR8AuTPpK5tkp44=
-----END ENCRYPTED PRIVATE KEY-----
)";

/// @brief a certificate whose names hold escaped characters, a T61String, a BMPString,
/// two OU values, two CN values, a multi-valued RDN, and attribute types that Go does
/// not name.
const std::string CERT_NAMES = R"(-----BEGIN CERTIFICATE-----
MIICGzCCAcGgAwIBAgIUB9VfRewbStY6eEYpBTBUmKVyCIwwCgYIKoZIzj0EAwIw
JzERMA8GA1UECgwIUGxhbnQgQ0ExEjAQBgNVBAMMCVJvb3Qgw6kgMTAeFw0yNjAx
MDEwMDAwMDBaFw0yNzAxMDEwMDAwMDBaMIHzMQswCQYDVQQGEwJVUzETMBEGA1UE
CAwKQ2FsaWZvcm5pYTETMBEGA1UEBxQKU8OjbyBQYXVsbzETMBEGA1UECgwKQWNt
ZSwgSW5jLjEMMAoGA1UECwwDRW5nMRcwFQYDVQQLHg4ATwBwAHMAIAA8ADEAPjEV
MBMGCSqGSIb3DQEJARYGYUBiLmNvMSIwDAYDVQQDDAVGaXJzdDASBgoJkiaJk/Is
ZAEBDAR1aWQxMR0wGwYDVQQDDBQgI0xlYWQrdHJhaWw7ICJxIiBcIDELMAkGA1UE
BRMCNDIxFzAVBgoJkiaJk/IsZAEZFgdleGFtcGxlMFkwEwYHKoZIzj0CAQYIKoZI
zj0DAQcDQgAEJJM9P9FoypCiKpA+sf0joTUjsn/8fXtQsMVmfCll58341BpIapc4
BD5Aj1vGkWPhV+AKJu5N5zvKwYyFtlcToDAKBggqhkjOPQQDAgNIADBFAiBA6VB9
rfX6G1JJjjTHxMPj/nkSh0AuTAWmd1ODKJ05yQIhAO05zs9wiDDkc+ob2L3wBKYW
zqJ/caxt+tVnaBYVCv4s
-----END CERTIFICATE-----
)";

/// @brief a certificate valid from 1960-01-01 to 9999-12-31, outside the range of a
/// Timestamp.
const std::string CERT_WIDE = R"(-----BEGIN CERTIFICATE-----
MIIBITCByKADAgECAhQrFoZ0JsEpQhxVZ0sKXm2nvdQRRzAKBggqhkjOPQQDAjAQ
MQ4wDAYDVQQDDAVSYW5nZTAgFw02MDAxMDEwMDAwMDBaGA85OTk5MTIzMTIzNTk1
OVowEDEOMAwGA1UEAwwFUmFuZ2UwWTATBgcqhkjOPQIBBggqhkjOPQMBBwNCAARb
wGFsINPokD/i+qd4xDFk8yw63w+aZaWie9VImzRjgnGx1iA8gXWcJW6imfSRIY6V
a44FT9kAWJH42k97G0sIMAoGCCqGSM49BAMCA0gAMEUCIQChfz9Ge4JjVsIixuXe
m5WVCIRhrUXR2YFLeitIWiKZFgIgJkv8d2zRLbW6Vf+Vd5u8fUSVUazIkA2tBdLK
FbGJbLw=
-----END CERTIFICATE-----
)";

/// @brief a certificate whose subject holds values that are not text: a BIT STRING and
/// a UniversalString of unknown types, and a BIT STRING for O.
const std::string CERT_VALUES = R"(-----BEGIN CERTIFICATE-----
MIIBfDCCASOgAwIBAgIBBzAKBggqhkjOPQQDAjBIMQ8wDQYDVQQDEwZ2YWx1ZXMx
CzAJBgMqAwQDAgeAMQ0wCwYDKgMFHAQAAABBMQswCQYDVQQKAwIHgDEMMAoGAyoD
BxYDaWE1MB4XDTI2MDEwMTAwMDAwMFoXDTI3MDEwMTAwMDAwMFowSDEPMA0GA1UE
AxMGdmFsdWVzMQswCQYDKgMEAwIHgDENMAsGAyoDBRwEAAAAQTELMAkGA1UECgMC
B4AxDDAKBgMqAwcWA2lhNTBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABJxOCBU2
j2WhizBYenYrDLiPyDpk9CJn0pCu76QfzwOHqDof0EEDoEJ7HsjaFwWsvN43TA4V
HAdzwWtaDe9txt8wCgYIKoZIzj0EAwIDRwAwRAIgW6bitmeh7G2crRAhhNXCI0CJ
w+edEQUKCRIq0WNuqNQCIHCuCQTfnoU/SOPymY4QWEbkGNnAtbVukxUcHKEQI011
-----END CERTIFICATE-----
)";

/// @brief a certificate whose subject holds a UTF8String that is not valid UTF-8.
const std::string CERT_BAD_UTF8 = R"(-----BEGIN CERTIFICATE-----
MIIBKjCB0aADAgECAgEHMAoGCCqGSM49BAMCMB8xEDAOBgNVBAMTB2JhZHV0Zjgx
CzAJBgNVBAoMAmH/MB4XDTI2MDEwMTAwMDAwMFoXDTI3MDEwMTAwMDAwMFowHzEQ
MA4GA1UEAxMHYmFkdXRmODELMAkGA1UECgwCYf8wWTATBgcqhkjOPQIBBggqhkjO
PQMBBwNCAAQEJRpbpUnksYbGZeU8BVh1vrIRV4MfxBHU14HPNkLEjzUouSTtddfN
vKDj4STNfDjCXnplcH9mwaJkVA1+IdpoMAoGCCqGSM49BAMCA0gAMEUCIGPutBaD
lMq7daL4Yd2ZzjEg6sbaFUhwneVfE8lxRd+3AiEAt6TfnSIAPVDAtVGxHrAxSBja
gh3RZClLMTaDcCidbus=
-----END CERTIFICATE-----
)";

/// @brief a certificate whose subject holds a BMPString with a surrogate pair.
const std::string CERT_BAD_BMP = R"(-----BEGIN CERTIFICATE-----
MIIBKzCB06ADAgECAgEHMAoGCCqGSM49BAMCMCAxDzANBgNVBAMTBmJhZGJtcDEN
MAsGA1UECh4E2D3eADAeFw0yNjAxMDEwMDAwMDBaFw0yNzAxMDEwMDAwMDBaMCAx
DzANBgNVBAMTBmJhZGJtcDENMAsGA1UECh4E2D3eADBZMBMGByqGSM49AgEGCCqG
SM49AwEHA0IABO6bl2Q9qM6/tzxEbUSCkFaQL50cSbZEWKnzP+smOOfXHXPGL+yg
NSaRzEx68mr2P89mQpkCtzQqMO4eSX2H65swCgYIKoZIzj0EAwIDRwAwRAIgWejw
YodVMp8wh5nLPbwVeHHA5S1WL0mylnd/QF6IzvACIH1/vLFnpK7LRbV8ImCyT7iP
W9WtvFisAUytADsOcOuK
-----END CERTIFICATE-----
)";

/// @brief a certificate whose subject and issuer hold CN=PLC_01 as a PrintableString,
/// which Go refuses for its underscore.
const std::string CERT_PLC = R"(-----BEGIN CERTIFICATE-----
MIIBDzCBtaADAgECAgEHMAoGCCqGSM49BAMCMBExDzANBgNVBAMTBlBMQ18wMTAe
Fw0yNjAxMDEwMDAwMDBaFw0yNzAxMDEwMDAwMDBaMBExDzANBgNVBAMTBlBMQ18w
MTBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABP6ShaQQAsVB4MXyrQhjY+i5TB2Q
mw0Kp2bTPGU1kbxeQ+YRsgu81HVE/oFLwg2RKKFplP5nX2hEqVdJ6eUzT/AwCgYI
KoZIzj0EAwIDSQAwRgIhAM6hUXFU3y33cK28Rggw0qUI/ESTeMYk3ruOD4Vi6f1m
AiEA61+Cv4ctjunZDcLqhyRWv1PVyPldZ5/gAOXI3QAozQs=
-----END CERTIFICATE-----
)";

/// @brief the private key of testutil::OTHER_CERTIFICATE.
const std::string KEY_B = R"(-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg160R6M902UlqFdVs
cetBa4/zrJdySu6u85NfP93UBWihRANCAAQVptDchQ5D8gi/awugzQ3JUil1+g10
jkxdWFNbI+EucovblNKkdnx+wzNGe1jaO1OInW0uD+ebM1sO2S6LCc4g
-----END PRIVATE KEY-----
)";
}

/// @brief it should read the names, validity, and fingerprints of a PEM certificate.
TEST(CertificateTest, ParsePem) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    ASSERT_EQ(cert.subject(), "CN=Test Client,O=Synnax");
    ASSERT_EQ(cert.issuer(), "CN=Test Client,O=Synnax");
    ASSERT_EQ(cert.uri(), "urn:synnax:test:certificate");
    ASSERT_EQ(cert.not_before(), telem::Timestamp(1767225600000000000));
    ASSERT_EQ(cert.not_after(), telem::Timestamp(4922899199000000000));
    ASSERT_EQ(cert.thumbprint(), "915D90FFF8FB63289202F5155CE6CBC027CC1C57");
    ASSERT_EQ(cert.sha1(), "915d90fff8fb63289202f5155ce6cbc027cc1c57");
    ASSERT_EQ(
        cert.sha256(),
        "7b42752d0bb377f9c35ac660d491fa8fa46e5b8885fd41a2650f19f8bd52309e"
    );
    ASSERT_EQ(cert.key_bits(), 256);
}

/// @brief it should give the subject and issuer as Go's pkix.Name.String() does.
TEST(CertificateTest, NamesMatchCore) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(CERT_NAMES));
    ASSERT_EQ(
        cert.subject(),
        "SERIALNUMBER=42,CN=\\ #Lead\\+trail\\; \\\"q\\\" \\\\\\ ,"
        "OU=Eng+OU=Ops \\<1\\>,O=Acme\\, Inc.,L=S\xC3\x83\xC2\xA3o Paulo,"
        "ST=California,C=US,0.9.2342.19200300.100.1.25=example,"
        "0.9.2342.19200300.100.1.1=uid1,1.2.840.113549.1.9.1=a@b.co"
    );
    ASSERT_EQ(cert.issuer(), "CN=Root \xC3\xA9 1,O=Plant CA");
}

/// @brief it should give a value that is not text as Go does: the DER as hex for an
/// unknown type, and nothing for a named type.
TEST(CertificateTest, NonTextValuesMatchCore) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(CERT_VALUES));
    ASSERT_EQ(
        cert.subject(),
        "CN=values,1.2.3.7=ia5,1.2.3.5=#1c0400000041,1.2.3.4=#03020780"
    );
}

/// @brief it should leave out a string value that is not UTF-8, also for an attribute
/// type that Go does not name.
TEST(CertificateTest, UnnamedValueNotUtf8LeftOut) {
    auto der = ASSERT_NIL_P(Certificate::parse(CERT_VALUES)).der();
    for (auto at = der.find("ia5"); at != std::string::npos; at = der.find("ia5", at))
        der[at + 2] = static_cast<char>(0xFF);
    ASSERT_EQ(
        ASSERT_NIL_P(Certificate::parse(der)).subject(),
        "CN=values,1.2.3.5=#1c0400000041,1.2.3.4=#03020780"
    );
}

/// @brief it should read a certificate whose names Go refuses as the Core reads it:
/// a value keeps its bytes when they are UTF-8, and is left out when they are not.
TEST(CertificateTest, NamesGoRefuses) {
    const auto plc = ASSERT_NIL_P(Certificate::parse(CERT_PLC));
    ASSERT_EQ(plc.subject(), "CN=PLC_01");
    ASSERT_EQ(plc.issuer(), "CN=PLC_01");
    for (const auto &[pem, name]: {
             std::pair{CERT_BAD_UTF8, "CN=badutf8"},
             std::pair{CERT_BAD_BMP, "CN=badbmp"},
         }) {
        const auto cert = ASSERT_NIL_P(Certificate::parse(pem));
        ASSERT_EQ(cert.subject(), name);
        ASSERT_EQ(cert.issuer(), name);
        ASSERT_EQ(cert.not_before(), telem::Timestamp(1767225600000000000));
        ASSERT_EQ(cert.not_after(), telem::Timestamp(1798761600000000000));
        ASSERT_EQ(cert.key_bits(), 256);
        ASSERT_EQ(cert.pem(), pem);
    }
}

/// @brief it should clamp the validity period to the range of a Timestamp, as the
/// Core does.
TEST(CertificateTest, ValidityClamps) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(CERT_WIDE));
    ASSERT_EQ(cert.not_before(), telem::Timestamp(0));
    ASSERT_EQ(cert.not_after(), telem::Timestamp::max());
}

/// @brief it should give the same certificate after a PEM or DER round trip.
TEST(CertificateTest, PemRoundTrip) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    const auto pem = cert.pem();
    ASSERT_EQ(pem, testutil::CERTIFICATE);
    ASSERT_TRUE(Certificate::is_pem(pem));
    ASSERT_EQ(ASSERT_NIL_P(Certificate::parse(pem)), cert);
    ASSERT_EQ(ASSERT_NIL_P(Certificate::parse(cert.der())), cert);
    ASSERT_FALSE(Certificate::is_pem(cert.der()));
}

/// @brief it should find a PEM header after leading white space.
TEST(CertificateTest, IsPemAfterWhitespace) {
    ASSERT_TRUE(Certificate::is_pem(" \t\r\n" + testutil::CERTIFICATE));
    ASSERT_FALSE(Certificate::is_pem(""));
    ASSERT_FALSE(Certificate::is_pem("not a certificate"));
}

/// @brief it should parse a PEM certificate block after other text or blocks, such as
/// the Bag Attributes that openssl pkcs12 writes, a UTF-8 byte order mark, or a key.
TEST(CertificateTest, ParsePemAfterOtherContent) {
    const auto expected = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    for (const auto &data: {
             "Bag Attributes\n    localKeyID: 01 00 00 00 \nsubject=/CN=Test Client\n" +
                 testutil::CERTIFICATE,
             "\xEF\xBB\xBF" + testutil::CERTIFICATE,
             testutil::KEY + testutil::CERTIFICATE,
         }) {
        ASSERT_TRUE(Certificate::is_pem(data));
        ASSERT_EQ(ASSERT_NIL_P(Certificate::parse(data)), expected);
    }
}

/// @brief it should find each certificate block in order, and skip other blocks, text,
/// and a block with no footer.
TEST(CertificateTest, PemBlocks) {
    const auto data = "text\n" + testutil::KEY + testutil::CERTIFICATE +
                      testutil::OTHER_CERTIFICATE +
                      "-----BEGIN CERTIFICATE-----\nAAAA\n";
    const auto blocks = Certificate::pem_blocks(data);
    ASSERT_EQ(blocks.size(), 2);
    ASSERT_EQ(std::string(blocks[0]) + "\n", testutil::CERTIFICATE);
    ASSERT_EQ(std::string(blocks[1]) + "\n", testutil::OTHER_CERTIFICATE);
    ASSERT_TRUE(Certificate::pem_blocks(testutil::KEY).empty());
}

/// @brief it should keep only the first certificate of a chain, and skip a later block
/// that is not valid.
TEST(CertificateTest, ParseChainKeepsFirst) {
    const auto expected = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    ASSERT_EQ(
        ASSERT_NIL_P(
            Certificate::parse(testutil::CERTIFICATE + testutil::OTHER_CERTIFICATE)
        ),
        expected
    );
    ASSERT_EQ(
        ASSERT_NIL_P(
            Certificate::parse(
                testutil::CERTIFICATE +
                "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
            )
        ),
        expected
    );
}

/// @brief it should treat a certificate with no footer as PEM, and fail to parse it.
TEST(CertificateTest, TruncatedPem) {
    const auto truncated = testutil::CERTIFICATE.substr(
        0,
        testutil::CERTIFICATE.find("-----END")
    );
    ASSERT_TRUE(Certificate::is_pem(truncated));
    ASSERT_OCCURRED_AS_P(Certificate::parse(truncated), INVALID);
}

/// @brief it should read DER that holds PEM text as DER, so that a forged certificate
/// cannot pass for the certificate that it holds.
TEST(CertificateTest, DerHoldingPem) {
    const auto der = testutil::create_der_holding(
        testutil::KEY,
        "urn:holder",
        testutil::OTHER_CERTIFICATE
    );
    ASSERT_TRUE(der.contains("-----BEGIN CERTIFICATE-----"));
    ASSERT_FALSE(Certificate::is_pem(der));
    ASSERT_TRUE(Certificate::pem_blocks(der).empty());
    const auto cert = ASSERT_NIL_P(Certificate::parse(der));
    ASSERT_EQ(cert.der(), der);
    ASSERT_NE(cert, ASSERT_NIL_P(Certificate::parse(testutil::OTHER_CERTIFICATE)));
}

/// @brief it should read text that starts with "0" as PEM, though DER starts with the
/// same byte.
TEST(CertificateTest, PemAfterLeadingZero) {
    const auto data = "0 comes first\n" + testutil::CERTIFICATE;
    ASSERT_TRUE(Certificate::is_pem(data));
    ASSERT_EQ(
        ASSERT_NIL_P(Certificate::parse(data)),
        ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE))
    );
}

/// @brief it should reject data that holds no certificate.
TEST(CertificateTest, ParseRejectsGarbage) {
    ASSERT_OCCURRED_AS_P(Certificate::parse("not a certificate"), INVALID);
    ASSERT_OCCURRED_AS_P(
        Certificate::parse(
            "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
        ),
        INVALID
    );
    ASSERT_OCCURRED_AS_P(
        Certificate::parse(
            "-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n"
        ),
        INVALID
    );
}

/// @brief it should read a NumericString name as Go does.
TEST(CertificateTest, NumericStringName) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(CERT_NUMERIC));
    ASSERT_EQ(cert.subject(), "SERIALNUMBER=42 7,CN=numeric,1.2.3.8=123");
}

/// @brief it should read a certificate renamed to a PrintableString that Go refuses,
/// and match its key.
TEST(CertificateTest, PrintableNamedMatchesKey) {
    const auto cert = ASSERT_NIL_P(
        Certificate::parse(
            testutil::create_printable_named(CERT_RSA, KEY_RSA, "PLC_01")
        )
    );
    ASSERT_EQ(cert.subject(), "CN=PLC_01");
    ASSERT_EQ(cert.key_bits(), 2048);
    ASSERT_NIL(cert.check_key(KEY_RSA));
}

/// @brief it should read a certificate that OpenSSL refuses as the Core does, and
/// match its key.
TEST(CertificateTest, RefusedCertificateMatchesKey) {
    const auto original = ASSERT_NIL_P(Certificate::parse(CERT_RSA));
    const auto cert = ASSERT_NIL_P(
        Certificate::parse(testutil::create_invalid_utf8_named(CERT_RSA, KEY_RSA))
    );
    ASSERT_EQ(cert.subject(), "");
    ASSERT_EQ(cert.issuer(), "");
    ASSERT_EQ(cert.uri(), "");
    ASSERT_EQ(cert.key_bits(), 2048);
    ASSERT_EQ(cert.not_before(), original.not_before());
    ASSERT_EQ(cert.not_after(), original.not_after());
    ASSERT_NIL(cert.check_key(KEY_RSA));
    ASSERT_OCCURRED_AS(cert.check_key(KEY_RSA_OTHER), KEY_INVALID);
}

/// @brief it should report the validity period.
TEST(CertificateTest, ValidAt) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    ASSERT_TRUE(cert.valid_at(telem::Timestamp::now()));
    ASSERT_TRUE(cert.valid_at(cert.not_before()));
    ASSERT_TRUE(cert.valid_at(cert.not_after()));
    ASSERT_FALSE(cert.valid_at(cert.not_after() + telem::SECOND));
    ASSERT_FALSE(cert.valid_at(cert.not_before() - telem::SECOND));
}

/// @brief it should accept the private key of the certificate.
TEST(CertificateTest, CheckKeyMatches) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    ASSERT_NIL(cert.check_key(testutil::KEY));
}

/// @brief it should skip the PEM blocks before the private key, such as the
/// certificate or EC PARAMETERS, as the Core does.
TEST(CertificateTest, CheckKeyAfterOtherBlocks) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    ASSERT_NIL(cert.check_key(testutil::CERTIFICATE + testutil::KEY));
    ASSERT_NIL(cert.check_key(
        "-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n"
        "-----END EC PARAMETERS-----\n" +
        testutil::KEY
    ));
}

/// @brief it should reject a key when the certificate holds no DER, or the key block
/// has no footer.
TEST(CertificateTest, CheckKeyMalformed) {
    ASSERT_OCCURRED_AS(Certificate().check_key(testutil::KEY), KEY_INVALID);
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    const auto err = cert.check_key(
        "-----BEGIN EC PARAMETERS-----\nBggqhkjOPQMBBw==\n"
        "-----END EC PARAMETERS-----\n-----BEGIN PRIVATE KEY-----\nAAAA\n"
    );
    ASSERT_MATCHES(err, KEY_INVALID);
    ASSERT_TRUE(err.data().starts_with("Failed to parse the private key: "))
        << err.data();
}

/// @brief it should reject the private key of another certificate.
TEST(CertificateTest, CheckKeyMismatched) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    const auto err = cert.check_key(KEY_B);
    ASSERT_MATCHES(err, KEY_INVALID);
    ASSERT_EQ(err.data(), "The private key does not match the certificate.");
}

/// @brief it should reject a private key that needs a password.
TEST(CertificateTest, CheckKeyEncrypted) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    const auto err = cert.check_key(KEY_ENCRYPTED);
    ASSERT_MATCHES(err, KEY_INVALID);
    ASSERT_EQ(err.data(), "The private key needs a password, which is not supported.");
}

/// @brief it should reject data that holds no private key.
TEST(CertificateTest, CheckKeyGarbage) {
    const auto cert = ASSERT_NIL_P(Certificate::parse(testutil::CERTIFICATE));
    const auto err = cert.check_key("not a key");
    ASSERT_MATCHES(err, KEY_INVALID);
    ASSERT_TRUE(err.data().starts_with("Failed to parse the private key: "))
        << err.data();
}
}
