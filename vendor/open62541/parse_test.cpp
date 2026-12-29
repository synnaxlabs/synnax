// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include "gtest/gtest.h"
#include "open62541/server.h"
#include "open62541/server_config_default.h"
#include "open62541/util.h"

/// @brief it should give the parsed RelativePath its own copy of a ReferenceType
/// NodeId with a string identifier.
TEST(ParseTest, RelativePathOwnsStringReferenceType) {
    UA_Server *server = UA_Server_new();
    const UA_NodeId ref_type = UA_NODEID_STRING(1, const_cast<char *>("MyRefType"));
    UA_ReferenceTypeAttributes attrs = UA_ReferenceTypeAttributes_default;
    attrs.displayName = UA_LOCALIZEDTEXT(nullptr, const_cast<char *>("MyRef"));
    ASSERT_EQ(
        UA_Server_addReferenceTypeNode(
            server,
            ref_type,
            UA_NODEID_NUMERIC(0, UA_NS0ID_NONHIERARCHICALREFERENCES),
            UA_NODEID_NUMERIC(0, UA_NS0ID_HASSUBTYPE),
            UA_QUALIFIEDNAME(1, const_cast<char *>("MyRef")),
            attrs,
            nullptr,
            nullptr
        ),
        UA_STATUSCODE_GOOD
    );
    UA_RelativePath path;
    ASSERT_EQ(
        UA_RelativePath_parseWithServer(
            server,
            &path,
            UA_STRING(const_cast<char *>("<1:MyRef>1:Foo"))
        ),
        UA_STATUSCODE_GOOD
    );
    ASSERT_EQ(path.elementsSize, 1);
    EXPECT_TRUE(UA_NodeId_equal(&path.elements[0].referenceTypeId, &ref_type));
    UA_RelativePath_clear(&path);
    UA_Server_delete(server);
}
