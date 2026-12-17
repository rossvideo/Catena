/*
 * Copyright 2026 Ross Video Ltd
 *
 * Redistribution and use in source and binary forms, with or without
 * modification, are permitted provided that the following conditions are met:
 *
 * 1. Redistributions of source code must retain the above copyright notice,
 * this list of conditions and the following disclaimer.
 *
 * 2. Redistributions in binary form must reproduce the above copyright notice,
 * this list of conditions and the following disclaimer in the documentation
 * and/or other materials provided with the distribution.
 *
 * 3. Neither the name of the copyright holder nor the names of its
 * contributors may be used to endorse or promote products derived from this
 * software without specific prior written permission.
 *
 * THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS"
 * AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE
 * IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
 * ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT HOLDER OR CONTRIBUTORS BE
 * LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR
 * CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF
 * SUBSTITUTE GOODS OR SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS
 * INTERRUPTION) HOWEVER CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN
 * CONTRACT, STRICT LIABILITY, OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE)
 * ARISING IN ANY WAY OUT OF THE USE OF THIS SOFTWARE, EVEN IF ADVISED OF THE
 * POSSIBILITY OF SUCH DAMAGE.
 */

/**
 * @brief Unit tests for Device.cpp
 * @author Zuhayr Sarker (zuhayr.sarker@rossvideo.com)
 * @author Nelson Daniels (nelson.daniels@rossvideo.com)
 * @author Keon Foster (keon.foster@rossvideo.com)
 * @date 2026-03-20
 * @copyright Copyright © 2026 Ross Video Ltd
 */

#include <gtest/gtest.h>
#include <Device.h>
#include <Authorizer.h>
#include <Status.h>
#include <LanguagePack.h>
#include <Logger.h>
#include <interface/device.pb.h>
#include <mocks/MockLanguagePack.h>
#include <mocks/MockParam.h>
#include <mocks/MockParamDescriptor.h>
#include <mocks/MockConstraint.h>
#include <mocks/MockMenuGroup.h>
#include <mocks/MockMenu.h>
#include <CommonTestHelpers.h>
#include <mocks/MockHeartbeat.h>
#include "Config.h"

using namespace catena::common;

class DeviceTest : public ::testing::Test {
protected:
    // Set up and tear down Google Logging
    static void SetUpTestSuite() {
        set_up_test_logs(UNITTEST_LOG_DIR, "DeviceTest");
    }

    static void TearDownTestSuite() {
    }

    DeviceTest() 
        : adminScope_(Scopes().getForwardMap().at(Scopes_e::kAdmin))
        , monitorScope_(Scopes().getForwardMap().at(Scopes_e::kMonitor)) {
    }

    // Helper class that provides access to connectionQueue_ vector
    class DummyDevice : public ::catena::common::Device {
      public:
        using Device::Device;  // Inherit constructors

        // Constructed and destructed by setUp() and tearDown()
        // because I don't want to have to override the constructors
        // to set up the mock heartbeat I just want to inherit them
        MockHeartbeat* mockHeartbeat;
        // Ownership flag to know if we should delete the mockHeartbeat
        // in the destructor. If initHeartbeat is called, the ownership
        // is transferred to the unique_ptr in Device and will be deleted
        // automatically.
        bool mockHeartbeatOwned;

        IHeartbeat* getHeartbeat() { return heartbeat_.get(); }

        void initHeartbeat() override {
            if (heartbeat_ != nullptr) {
                // Heartbeat already initialized, do nothing
                return;
            }
            // Use the mockHeartbeat instance
            heartbeat_ = std::unique_ptr<IHeartbeat>(mockHeartbeat);
            // transfer ownership to heartbeat_, mark mockHeartbeat no longer owned
            mockHeartbeatOwned = false;
        }

        // Exposes the protected initHeartbeat method for testing
        void coverInitHeartbeat() {
            Device::initHeartbeat();
        }
    };
    
    void SetUp() override {
        // Create a device with basic parameters
        device_ = std::make_unique<DummyDevice>(
            1,  // slot
            st2138::Device_DetailLevel_FULL,  // detail_level
            std::vector<std::string>{"admin"},  // access_scopes
            "admin",  // default_scope
            true,  // multi_set_enabled
            true   // subscriptions
        );
        
        // Create English language pack (shipped)
        englishPack_ = std::make_shared<LanguagePack>(
            "en",  // language code
            "English",  // name
            LanguagePack::ListInitializer{
                {"greeting", "Hello"},
                {"parting", "Goodbye"},
                {"welcome", "Welcome"}
            },
            *device_
        );
        
        // Create French language pack (shipped)
        frenchPack_ = std::make_shared<LanguagePack>(
            "fr",  // language code
            "French",  // name
            LanguagePack::ListInitializer{
                {"greeting", "Bonjour"},
                {"parting", "Au revoir"},
                {"welcome", "Bienvenue"}
            },
            *device_
        );

        device_->mockHeartbeat = new MockHeartbeat();
        device_->mockHeartbeatOwned = true;

        // Add a minimal set parameter to the device
        auto minimalSetParam = std::make_shared<MockParam>();
        auto minimalSetDescriptor = std::make_shared<MockParamDescriptor>();
        mockParams_.push_back(minimalSetParam);
        mockDescriptors_.push_back(minimalSetDescriptor);
        
        setupMockParam(*minimalSetParam, "/minimalSetParam", *minimalSetDescriptor, false, 0, monitorScope_);
        EXPECT_CALL(*minimalSetDescriptor, minimalSet())
            .WillRepeatedly(testing::Return(true));
        static std::unordered_map<std::string, IParamDescriptor*> empty_sub_params;
        EXPECT_CALL(*minimalSetDescriptor, getAllSubParams())
            .WillRepeatedly(testing::ReturnRef(empty_sub_params));
        EXPECT_CALL(*minimalSetParam, getDescriptor())
            .WillRepeatedly(testing::ReturnRef(*minimalSetDescriptor));
        EXPECT_CALL(*minimalSetParam, toProto(testing::An<st2138::Param&>(), testing::_))
            .WillRepeatedly(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
                param.set_type(st2138::ParamType::INT32);
                return catena::exception_with_status("", catena::StatusCode::OK);
            }));
        device_->addItem("minimalSetParam", minimalSetParam.get());

        // Set up copy expectation for the fixture parameter to avoid warnings in getTopLevelParams
        EXPECT_CALL(*minimalSetParam, copy())
        .WillRepeatedly(testing::Invoke([]() -> std::unique_ptr<IParam> {
            return std::make_unique<MockParam>();
        }));

        // Using the admin/monitor tokens from CommonTestHelpers.h
        std::string adminToken = getJwsToken(Scopes().getForwardMap().at(Scopes_e::kAdmin) + ":w");
        adminAuthz_ = std::make_unique<Authorizer>(adminToken);
        std::string monitorToken = getJwsToken(Scopes().getForwardMap().at(Scopes_e::kMonitor));
        monitorAuthz_ = std::make_unique<Authorizer>(monitorToken);

    }

    void TearDown() override {
        if (device_->mockHeartbeatOwned && device_->mockHeartbeat) {
            delete device_->mockHeartbeat;
        }
        device_->mockHeartbeat = nullptr;
        device_->mockHeartbeatOwned = false;
    }

    std::unique_ptr<DummyDevice> device_;
    std::unique_ptr<Authorizer> adminAuthz_;
    std::unique_ptr<Authorizer> monitorAuthz_;
    std::shared_ptr<LanguagePack> englishPack_;
    std::shared_ptr<LanguagePack> frenchPack_;
    
    // Common authorization scopes
    const std::string adminScope_;
    const std::string monitorScope_;
    
    // Store params and descriptors to keep them alive
    std::vector<std::shared_ptr<MockParam>> mockParams_;
    std::vector<std::shared_ptr<MockParamDescriptor>> mockDescriptors_;
 
    // Helper function for multi-set value tests
    std::shared_ptr<MockParam> createMultiSetMockParam(const std::string& oid, const std::string& errorMsg = "", bool stateless = false) {
        auto mockParam = std::make_shared<MockParam>();
        auto mockDescriptor = std::make_shared<MockParamDescriptor>();
        mockParams_.push_back(mockParam);
        mockDescriptors_.push_back(mockDescriptor);
        
        setupMockParam(*mockParam, oid, *mockDescriptor, false, 0, adminScope_, stateless);
        
        EXPECT_CALL(*mockParam, getDescriptor())
            .WillRepeatedly(testing::ReturnRef(*mockDescriptor));
        EXPECT_CALL(*mockParam, copy())
            .WillOnce(testing::Invoke([errorMsg]() { 
                auto mock = std::make_unique<MockParam>();
                if (errorMsg.empty()) {
                    // Success case - no error message
                    EXPECT_CALL(*mock, validateSetValue(testing::_, testing::_, testing::_, testing::_))
                        .WillOnce(testing::Invoke([](const st2138::Value&, catena::common::Path::Index, const IAuthorizer&, catena::exception_with_status& status) {
                            status = catena::exception_with_status("", catena::StatusCode::OK);
                            return true;
                        }));
                } else if (errorMsg.find("exception") != std::string::npos) {
                    // Exception case - throw during copy
                    throw catena::exception_with_status(errorMsg, catena::StatusCode::INTERNAL);
                } else {
                    // Validation failure case - return false with error message
                    EXPECT_CALL(*mock, validateSetValue(testing::_, testing::_, testing::_, testing::_))
                        .WillOnce(testing::Invoke([errorMsg](const st2138::Value&, catena::common::Path::Index, const IAuthorizer&, catena::exception_with_status& status) {
                            status = catena::exception_with_status(errorMsg, catena::StatusCode::INVALID_ARGUMENT);
                            return false;
                        }));
                }
                return mock;
            }))
            .WillOnce(testing::Invoke([]() { 
                auto mock = std::make_unique<MockParam>();
                EXPECT_CALL(*mock, resetValidate())
                    .Times(1);
                return mock;
            }));
        
        return mockParam;
    }

    std::shared_ptr<MockParam> createGetValueMockParam(const std::string& oid, const std::string& returnValue = "", int returnInt = 0, const std::string& errorMsg = "", bool throwException = false) {
        auto mockParam = std::make_shared<MockParam>();
        auto mockDescriptor = std::make_shared<MockParamDescriptor>();
        mockParams_.push_back(mockParam);
        mockDescriptors_.push_back(mockDescriptor);
        
        setupMockParam(*mockParam, oid, *mockDescriptor, false, 0, adminScope_);
        
        EXPECT_CALL(*mockParam, getDescriptor())
            .WillRepeatedly(testing::ReturnRef(*mockDescriptor));
        EXPECT_CALL(*mockParam, copy())
            .WillRepeatedly(testing::Invoke([returnValue, returnInt, errorMsg, throwException]() { 
                auto copiedMock = std::make_unique<MockParam>();
                
                if (errorMsg.empty()) {
                    // Success case
                    EXPECT_CALL(*copiedMock, toProto(testing::Matcher<st2138::Value&>(testing::_), testing::_))
                        .WillOnce(testing::Invoke([returnValue, returnInt](st2138::Value& dst, const IAuthorizer&) {
                            if (!returnValue.empty()) {
                                dst.set_string_value(returnValue);
                            } else {
                                dst.set_int32_value(returnInt);
                            }
                            return catena::exception_with_status("", catena::StatusCode::OK);
                        }));
                } else if (throwException) {
                    // Exception case
                    EXPECT_CALL(*copiedMock, toProto(testing::Matcher<st2138::Value&>(testing::_), testing::_))
                        .WillOnce(testing::Throw(std::runtime_error(errorMsg)));
                } else {
                    // Error case
                    EXPECT_CALL(*copiedMock, toProto(testing::Matcher<st2138::Value&>(testing::_), testing::_))
                        .WillOnce(testing::Invoke([errorMsg](st2138::Value&, const IAuthorizer&) {
                            return catena::exception_with_status(errorMsg, catena::StatusCode::PERMISSION_DENIED);
                        }));
                }
                
                return copiedMock;
            }));
        
        return mockParam;
    }
    
    // Helper struct to represent a multi-set payload 
    struct MultiSetPayloadValue {
        std::string oid;
        std::string stringValue;
        int intValue;
        bool isString;
        
        MultiSetPayloadValue(const std::string& oid, int intValue) : oid(oid), intValue(intValue), isString(false) {}
        MultiSetPayloadValue(const std::string& oid, const std::string& stringValue) : oid(oid), stringValue(stringValue), isString(true) {}
    };
    
    // Helper function to create a MultiSetValuePayload from a vector of values
    st2138::MultiSetValuePayload createMultiSetPayload(const std::vector<MultiSetPayloadValue>& values) {
        st2138::MultiSetValuePayload payload;
        
        for (const auto& val : values) {
            auto* setValue = payload.add_values();
            setValue->set_oid(val.oid);
            auto* value = setValue->mutable_value();
            
            if (val.isString) {
                value->set_string_value(val.stringValue);
            } else {
                value->set_int32_value(val.intValue);
            }
        }
        
        return payload;
    }

};

// ======== 0. Initial Setup ========

// 0.1 - Test device creation
TEST_F(DeviceTest, Device_Create) {
    EXPECT_EQ(device_->slot(), 1);
    EXPECT_EQ(device_->detail_level(), st2138::Device_DetailLevel_FULL);
    EXPECT_TRUE(device_->subscriptions());
    EXPECT_EQ(device_->getDefaultScope(), "admin");
}

// ======== 1. Multi-Set Tests ========

// --- TryMultiSetValue Tests ---

// 1.1: Success Case - Multi-Set Value with Single Value
TEST_F(DeviceTest, TryMultiSetValue_SingleValue) {
    auto mockParam = createMultiSetMockParam("/param1");
    device_->addItem("param1", mockParam.get());
    
    auto payload = createMultiSetPayload({{"/param1", 42}});
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_TRUE(result);
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 1.2: Success Case - Multi-Set Value with Multiple Parameters
TEST_F(DeviceTest, TryMultiSetValue_MultipleParams) {
    auto mockParam1 = createMultiSetMockParam("/param1");
    auto mockParam2 = createMultiSetMockParam("/param2");
    
    device_->addItem("param1", mockParam1.get());
    device_->addItem("param2", mockParam2.get());
    
    auto payload = createMultiSetPayload({
        {"/param1/3", 42},
        {"/param2", "test"}
    });
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_TRUE(result);
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 1.3: Error Case - Multi-Set Value with Multi-Set Disabled
TEST_F(DeviceTest, TryMultiSetValue_MultiSetDisabled) {
    // Create a device with multi-set disabled
    auto deviceDisabled = std::make_unique<Device>(
        1,  // slot
        st2138::Device_DetailLevel_FULL,  // detail_level
        std::vector<std::string>{"admin"},  // access_scopes
        "admin",  // default_scope
        false,  // multi_set_enabled - DISABLED
        true   // subscriptions
    );
    
    auto payload = createMultiSetPayload({
        {"/param1", 42},
        {"/param2", "test"}
    });

    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = deviceDisabled->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_FALSE(result);
    EXPECT_EQ(status.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(status.what()), "Multi-set is disabled for the device in slot 1");
}

// 1.4: Error Case - Multi-Set Value with Overlapping OIDs
TEST_F(DeviceTest, TryMultiSetValue_OverlappingOids) {
    auto mockParam1 = createMultiSetMockParam("/param1");
    device_->addItem("param1", mockParam1.get());
    
    auto payload = createMultiSetPayload({
        {"/param1", 42},
        {"/param1", "test"}
    });
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_FALSE(result);
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Overlapping actions for /param1 and /param1");
}

// 1.5: Error Case - Multi-Set Value with Catena Exception
TEST_F(DeviceTest, TryMultiSetValue_CatenaException) {
    auto mockParam = createMultiSetMockParam("/param1", "Test catena exception");
    device_->addItem("param1", mockParam.get());
    
    auto payload = createMultiSetPayload({
        {"/param1", 42}
    });
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_FALSE(result);
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Test catena exception");
}

// 1.6: Error Case - Multi-Set Value with Empty Payload
TEST_F(DeviceTest, TryMultiSetValue_EmptyPayload) {
    auto payload = createMultiSetPayload({});
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_TRUE(result);
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 1.7: Error Case - Multi-Set Value with Authorization Failure
TEST_F(DeviceTest, TryMultiSetValue_AuthFailure) {
    // Create mock parameter manually
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - admin token has st2138:adm:w scope
    setupMockParam(*mockParam, "/param1", *mockDescriptor, false, 0, adminScope_);
    
    // Set up getDescriptor expectation
    EXPECT_CALL(*mockParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor));

    device_->addItem("param1", mockParam.get());
    
    auto payload = createMultiSetPayload({
        {"/param1", 42}
    });
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *monitorAuthz_);
    
    EXPECT_FALSE(result);
    EXPECT_EQ(status.status, catena::StatusCode::PERMISSION_DENIED);
}

// 1.8: Error Case - Multi-Set Value with Validation Failure
TEST_F(DeviceTest, TryMultiSetValue_ValidationFailure) {
    auto mockParam1 = createMultiSetMockParam("/param1");
    auto mockParam2 = createMultiSetMockParam("/param2", "Validation failed");
    
    device_->addItem("param1", mockParam1.get());
    device_->addItem("param2", mockParam2.get());
    
    auto payload = createMultiSetPayload({
        {"/param1", 42},
        {"/param2", "test"}
    });
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    bool result = device_->tryMultiSetValue(payload, status, *adminAuthz_);
    
    EXPECT_FALSE(result);
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Validation failed");
}

// --- commitMultiSetValue Tests ---

// 1.9: Success Case - Test commitMultiSetValue with single value
TEST_F(DeviceTest, CommitMultiSetValue_SingleValue) {
    // Create mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - admin token has st2138:adm:w scope
    setupMockParam(*mockParam, "/param1", *mockDescriptor, false, 0, adminScope_);

    // Set up expectations for copy() - return mocks that handle fromProto and resetValidate
    EXPECT_CALL(*mockParam, copy())
    //add adminScope_ to scope list
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/param1", *mockDescriptor, false, 0, adminScope_);
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    
    device_->addItem("param1", mockParam.get());
    
    // Create a payload with single value
    auto payload = createMultiSetPayload({
        {"/param1", 42}
    });
    
    // Test the commit
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should succeed
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 1.9: Success Case - Test commitMultiSetValue with single value
TEST_F(DeviceTest, CommitMultiSetValue_SingleValueStateless) {
    // Create mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - admin token has st2138:adm:w scope
    setupMockParam(*mockParam, "/param1", *mockDescriptor, false, 0, adminScope_, true);

    // Set up expectations for copy() - return mocks that handle fromProto and resetValidate
    EXPECT_CALL(*mockParam, copy())
    //add adminScope_ to scope list
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/param1", *mockDescriptor, false, 0, adminScope_, true);
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    
    device_->addItem("param1", mockParam.get());
    
    // Create a payload with single value
    auto payload = createMultiSetPayload({
        {"/param1", 42}
    });
    
    // Test the commit
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should succeed
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 1.10: Success Case - Test commitMultiSetValue with regular parameters
TEST_F(DeviceTest, CommitMultiSetValue_RegularParams) {
    // Create mock parameters for regular parameters
    auto mockRegularParam1 = std::make_shared<MockParam>();
    auto mockRegularParam2 = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    
    setupMockParam(*mockRegularParam1, "/param1", *mockDescriptor1, false, 0, adminScope_);
    setupMockParam(*mockRegularParam2, "/param2", *mockDescriptor2, false, 0, adminScope_);
    
    // Set up expectations for regular parameters (direct path access)
    EXPECT_CALL(*mockRegularParam1, copy())
        .WillOnce(testing::Invoke([mockDescriptor1, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/param1", *mockDescriptor1, false, 0, adminScope_);
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    EXPECT_CALL(*mockRegularParam2, copy())
        .WillOnce(testing::Invoke([mockDescriptor2, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/param2", *mockDescriptor2, false, 0, adminScope_);
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    
    device_->addItem("param1", mockRegularParam1.get());
    device_->addItem("param2", mockRegularParam2.get());
    
    // Track signal emissions
    std::vector<std::pair<std::string, const IParam*>> signalEmissions;
    auto signalConnection = device_->getValueSetByClient().connect(
        [&signalEmissions](const std::string& oid, const IParam* param) {
            signalEmissions.emplace_back(oid, param);
        }
    );
    
    // Create a payload with regular parameters
    auto payload = createMultiSetPayload({
        {"/param1", 42},
        {"/param2", "test"}
    });
    
    // Test the commit
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should succeed
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    
    // Should have emitted two signals (one for each parameter)
    EXPECT_EQ(signalEmissions.size(), 2);
    
    // Check signal emissions in order
    EXPECT_EQ(signalEmissions[0].first, "/param1");
    EXPECT_NE(signalEmissions[0].second, nullptr);
    
    EXPECT_EQ(signalEmissions[1].first, "/param2");
    EXPECT_NE(signalEmissions[1].second, nullptr);
}

// 1.11: Success Case - Test commitMultiSetValue with array append operation (addBack)
TEST_F(DeviceTest, CommitMultiSetValue_ArrayAppend) {
    // Create parameter hierarchy using the helper
    auto arrayParamDescInfo = ParamHierarchyBuilder::createDescriptor("/arrayParam");
    
    // Create mock parameters with proper descriptors
    auto mockArrayParam = std::make_shared<MockParam>();
    
    // Set up array parameter (isArray = true, size = 5)
    setupMockParam(*mockArrayParam, "/arrayParam", *arrayParamDescInfo.descriptor, true, 5, adminScope_);
    
    // Set up expectations for array parameter copy
    EXPECT_CALL(*mockArrayParam, copy())
        .WillOnce(testing::Invoke([arrayParamDescInfo, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/arrayParam", *arrayParamDescInfo.descriptor, false, 5, adminScope_);
            // Set up expectations for the copied mock to handle array append operation
            EXPECT_CALL(*mock, addBack(testing::_, testing::_))
                .WillOnce(testing::Invoke([arrayParamDescInfo, this](const IAuthorizer&, catena::exception_with_status& status) {
                    status = catena::exception_with_status("", catena::StatusCode::OK);
                    auto appendedMock = std::make_unique<MockParam>();
                    setupMockParam(*appendedMock, "/arrayMember", *arrayParamDescInfo.descriptor, false, 0, adminScope_);
                    EXPECT_CALL(*appendedMock, fromProto(testing::_, testing::_))
                        .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                            return catena::exception_with_status("", catena::StatusCode::OK);
                        }));
                    return std::unique_ptr<IParam>(std::move(appendedMock));
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    
    device_->addItem("arrayParam", mockArrayParam.get());
    
    // Track signal emissions
    std::vector<std::pair<std::string, const IParam*>> signalEmissions;
    auto signalConnection = device_->getValueSetByClient().connect(
        [&signalEmissions](const std::string& oid, const IParam* param) {
            signalEmissions.emplace_back(oid, param);
        }
    );
    
    // Create a payload with array append operation
    auto payload = createMultiSetPayload({
        {"/arrayParam/-", "appended"}
    });
    
    // Test the commit
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should succeed
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    
    // Should have emitted one signal for the array append operation
    EXPECT_EQ(signalEmissions.size(), 1);
    
    // Check signal emission
    EXPECT_EQ(signalEmissions[0].first, "/arrayParam/-");
    EXPECT_NE(signalEmissions[0].second, nullptr);
}

// 1.12: Success Case - Test commitMultiSetValue with array parameters (indexed access)
TEST_F(DeviceTest, CommitMultiSetValue_ArrayParams) {
    // Create parameter hierarchy using the helper
    auto arrayParamDescInfo = ParamHierarchyBuilder::createDescriptor("/arrayParam");
    
    // Create mock parameters with proper descriptors
    auto mockArrayParam = std::make_shared<MockParam>();
    
    // Set up array parameter (isArray = true, size = 5)
    setupMockParam(*mockArrayParam, "/arrayParam", *arrayParamDescInfo.descriptor, true, 5, adminScope_);
    
    // Set up expectations for array parameter copy
    EXPECT_CALL(*mockArrayParam, copy())
        .WillOnce(testing::Invoke([arrayParamDescInfo, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/arrayParam", *arrayParamDescInfo.descriptor, false, 5, adminScope_);
            
            // Set up expectations for the copied mock to handle array element access
            EXPECT_CALL(*mock, getParam(testing::_, testing::_, testing::_))
                .WillOnce(testing::Invoke([arrayParamDescInfo, this](catena::common::Path& path, const IAuthorizer&, catena::exception_with_status& status) {
                    status = catena::exception_with_status("", catena::StatusCode::OK);
                    auto elementMock = std::make_unique<MockParam>();
                    setupMockParam(*elementMock, "/arrayParam", *arrayParamDescInfo.descriptor, false, 5, adminScope_);
                    EXPECT_CALL(*elementMock, fromProto(testing::_, testing::_))
                        .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                            return catena::exception_with_status("", catena::StatusCode::OK);
                        }));
                    return std::unique_ptr<IParam>(std::move(elementMock));
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));
    
    device_->addItem("arrayParam", mockArrayParam.get());
    
    // Track signal emissions
    std::vector<std::pair<std::string, const IParam*>> signalEmissions;
    auto signalConnection = device_->getValueSetByClient().connect(
        [&signalEmissions](const std::string& oid, const IParam* param) {
            signalEmissions.emplace_back(oid, param);
        }
    );
    
    // Create a payload with array indexed access
    auto payload = createMultiSetPayload({
        {"/arrayParam/3", 100}
    });
    
    // Test the commit
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should succeed
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    
    // Should have emitted one signal for the array indexed access
    EXPECT_EQ(signalEmissions.size(), 1);
    
    // Check signal emission
    EXPECT_EQ(signalEmissions[0].first, "/arrayParam/3");
    EXPECT_NE(signalEmissions[0].second, nullptr);
}

// 1.13: Error Case - Test commitMultiSetValue with Catena exception
TEST_F(DeviceTest, CommitMultiSetValue_CatenaException) {
    // Create mock parameter
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/param1", *mockDescriptor, false, 0, adminScope_);
    
    // Set up expectations for copy to throw exception
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([]() -> std::unique_ptr<catena::common::IParam> { 
            throw catena::exception_with_status("Test catena exception", catena::StatusCode::INTERNAL);
        }));
    
    device_->addItem("param1", mockParam.get());
    
    auto payload = createMultiSetPayload({
        {"/param1", 42}
    });
    
    // Test the commit - should throw an exception
    catena::exception_with_status status{"", catena::StatusCode::OK};
    status = device_->commitMultiSetValue(payload, *adminAuthz_);
    
    // Should fail with internal error
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Test catena exception");
}

// ======== 2. Set/Get Value Tests ========

// --- Set Value Tests ---

// 2.1: Success Case - Set Value String
TEST_F(DeviceTest, SetValue_String) {
    // Create a mock parameter that accepts string values
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/setParam", *mockDescriptor, false, 0, adminScope_);

    // Setup 3 copies of the mock param: validation, reset, commit
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([mockDescriptor, this]() {        
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/setParam", *mockDescriptor, false, 0, adminScope_);
            // First copy is for validation - expect validateSetValue
            EXPECT_CALL(*mock, validateSetValue(testing::_, testing::_, testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, catena::common::Path::Index, const IAuthorizer&, catena::exception_with_status& status) {
                    status = catena::exception_with_status("", catena::StatusCode::OK);
                    return true;
                }));
            return mock;
        }))
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/setParam", *mockDescriptor, false, 0, adminScope_);
            // Second copy is for reset in tryMultiSetValue cleanup - expect resetValidate
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }))
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/setParam", *mockDescriptor, false, 0, adminScope_);
            // Third copy is for commit - expect fromProto and resetValidate
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));

    device_->addItem("setParam", mockParam.get());

    // Create value to set
    st2138::Value value;
    value.set_string_value("new_value");

    // Test setting the value using the ST 2138 form (no leading '/')
    auto status = device_->setValue("setParam", value, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 2.2: Success Case - Set Value Integer
TEST_F(DeviceTest, SetValue_Integer) {
    // Create a mock parameter that accepts integer values
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/intSetParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor));

    // Setup 3 copies of the mock param: validation, reset, commit
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/intSetParam", *mockDescriptor, false, 0, adminScope_);
            // First copy is for validation - expect validateSetValue
            EXPECT_CALL(*mock, validateSetValue(testing::_, testing::_, testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, catena::common::Path::Index, const IAuthorizer&, catena::exception_with_status& status) {
                    status = catena::exception_with_status("", catena::StatusCode::OK);
                    return true;
                }));
            return mock;
        }))
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/intSetParam", *mockDescriptor, false, 0, adminScope_);
            // Second copy is for reset in tryMultiSetValue cleanup - expect resetValidate
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }))
        .WillOnce(testing::Invoke([mockDescriptor, this]() { 
            auto mock = std::make_unique<MockParam>();
            setupMockParam(*mock, "/intSetParam", *mockDescriptor, false, 0, adminScope_);
            // Third copy is for commit - expect fromProto and resetValidate
            EXPECT_CALL(*mock, fromProto(testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, const IAuthorizer&) {
                    return catena::exception_with_status("", catena::StatusCode::OK);
                }));
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));

    device_->addItem("intSetParam", mockParam.get());
    
    // Create value to set
    st2138::Value value;
    value.set_int32_value(100);
    
    // Test setting the value
    auto status = device_->setValue("/intSetParam", value, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
}

// 2.3: Error Case - Set Value Validation Failed
TEST_F(DeviceTest, SetValue_ValidationFailed) {
    // Create a mock parameter that fails validation
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/invalidParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor));

    // Setup 2 copies of the mock param: validation, reset
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([]() { 
            auto mock = std::make_unique<MockParam>();
            // First copy is for validation - expect validateSetValue to fail
            EXPECT_CALL(*mock, validateSetValue(testing::_, testing::_, testing::_, testing::_))
                .WillOnce(testing::Invoke([](const st2138::Value&, catena::common::Path::Index, const IAuthorizer&, catena::exception_with_status& status) {
                    status = catena::exception_with_status("Validation failed", catena::StatusCode::INVALID_ARGUMENT);
                    return false;
                }));
            return mock;
        }))
        .WillOnce(testing::Invoke([]() { 
            auto mock = std::make_unique<MockParam>();
            // Second copy is for reset - expect resetValidate
            EXPECT_CALL(*mock, resetValidate())
                .Times(1);
            return mock;
        }));

    device_->addItem("invalidParam", mockParam.get());
    
    // Create value to set
    st2138::Value value;
    value.set_string_value("invalid_value");
    
    // Test setting the value - should fail validation
    auto status = device_->setValue("/invalidParam", value, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Validation failed");
}

// --- Get Value Tests ---

// 2.4: Success Case - Get Value String
TEST_F(DeviceTest, GetValue_String) {
    // Create a mock parameter that returns a string value
    auto mockParam = createGetValueMockParam("/testParam", "test_value");

    device_->addItem("testParam", mockParam.get());

    // Test getting the value
    st2138::Value result;
    auto status = device_->getValue("/testParam", result, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_EQ(result.string_value(), "test_value");
}

// 2.4b: Success Case - Get Value with an fqoid that has no leading '/'
TEST_F(DeviceTest, GetValue_NoLeadingSlash) {
    auto mockParam = createGetValueMockParam("/testParam", "test_value");

    device_->addItem("testParam", mockParam.get());

    st2138::Value result;
    auto status = device_->getValue("testParam", result, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_EQ(result.string_value(), "test_value");
}

// 2.5: Success Case - Get Value Integer
TEST_F(DeviceTest, GetValue_Integer) {
    // Create a mock parameter that returns an integer value
    auto mockParam = createGetValueMockParam("/intParam", "", 42);
    device_->addItem("intParam", mockParam.get());

    // Test getting the value
    st2138::Value result;
    auto status = device_->getValue("/intParam", result, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_EQ(result.int32_value(), 42);
}

// 2.6: Error Case - Get Value Invalid Json Pointer
TEST_F(DeviceTest, GetValue_InvalidJsonPointer) {
    st2138::Value result;
    auto status = device_->getValue("/invalid pointer", result, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
}

// 2.7: Error Case - Get Value Path Not Found
TEST_F(DeviceTest, GetValue_PathNotFound) {
    st2138::Value result;
    auto status = device_->getValue("/nonexistent", result, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(status.what()), "Param /nonexistent does not exist");
}

// 2.8: Error Case - Get Value Not Authorized
TEST_F(DeviceTest, GetValue_NotAuthorized) {
    auto mockParam = createGetValueMockParam("/authParam", "", 0, "Not authorized");
    device_->addItem("authParam", mockParam.get());
    st2138::Value result;
    auto status = device_->getValue("/authParam", result, *monitorAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(status.what()), "Not authorized to read the param /authParam");
}

// 2.9: Error Case - Get Value Index Out of Bounds
TEST_F(DeviceTest, GetValue_IndexOutOfBounds) {
    st2138::Value result;
    auto status = device_->getValue("/param/-", result, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OUT_OF_RANGE);
    EXPECT_EQ(std::string(status.what()), "Index out - of bounds in path /param/-");
}

// 2.10: Error Case - Get Value Internal Exception
TEST_F(DeviceTest, GetValue_InternalException) {
    // Create a mock parameter that throws std::exception
    auto mockParam = createGetValueMockParam("/errorParam", "", 0, "Internal error in toProto", true);
    device_->addItem("errorParam", mockParam.get());
    
    st2138::Value result;
    auto status = device_->getValue("/errorParam", result, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Internal error in toProto");
}

// 2.11: Error Case - Get Value Unknown Exception
TEST_F(DeviceTest, GetValue_UnknownException) {
    // Create a mock parameter that throws unknown exception
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/unknownParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor));
    EXPECT_CALL(*mockParam, copy())
        .WillRepeatedly(testing::Invoke([]() { 
            auto copiedMock = std::make_unique<MockParam>();
            EXPECT_CALL(*copiedMock, toProto(testing::Matcher<st2138::Value&>(testing::_), testing::_))
                .WillOnce(testing::Invoke([](st2138::Value&, const IAuthorizer&) -> catena::exception_with_status {
                    throw 42; // Throw an int (unknown exception type)
                }));
            return copiedMock;
        }));
    
    device_->addItem("unknownParam", mockParam.get());
    
    st2138::Value result;
    auto status = device_->getValue("/unknownParam", result, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::UNKNOWN);
    EXPECT_EQ(std::string(status.what()), "Unknown error");
}

// ======== 3. Language Tests ========

// --- Get Language Tests ---

// 3.1: Success Case - Test hasLanguage
TEST_F(DeviceTest, HasLanguage) {
    EXPECT_TRUE(device_->hasLanguage("en"));
    EXPECT_FALSE(device_->hasLanguage("nonexistent"));
}

// 3.2: Success Case - Language Pack Get
TEST_F(DeviceTest, LanguagePack_Get) {
    // Test getting a shipped language pack (English)
    
    Device::ComponentLanguagePack pack;
    auto result = device_->getLanguagePack("en", pack);
    EXPECT_EQ(result.status, catena::StatusCode::OK);
    EXPECT_EQ(pack.language(), "en");
    EXPECT_EQ(pack.language_pack().name(), "English");
    
    // Test getting another shipped language pack (French)
    Device::ComponentLanguagePack pack2;
    result = device_->getLanguagePack("fr", pack2);
    EXPECT_EQ(result.status, catena::StatusCode::OK);
    EXPECT_EQ(pack2.language(), "fr");
    EXPECT_EQ(pack2.language_pack().name(), "French");
}

// 3.3: Error Case - Language Pack with Empty ID
TEST_F(DeviceTest, LanguagePack_Get_EmptyLanguageId) {
    Device::ComponentLanguagePack pack;
    auto result = device_->getLanguagePack("", pack);
    EXPECT_EQ(result.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(result.what()), "Language ID is empty");
}

// 3.4: Error Case - Language Pack Not Found
TEST_F(DeviceTest, LanguagePack_Get_NotFound) {
    Device::ComponentLanguagePack pack;
    auto result = device_->getLanguagePack("nonexistent", pack);
    EXPECT_EQ(result.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(result.what()), "Language pack 'nonexistent' not found");
}

// 3.5: Error Case - Language Pack Get Internal Error
TEST_F(DeviceTest, LanguagePack_Get_InternalError) {
    // Create a mock language pack that throws std::exception
    auto mockLanguagePack = std::make_shared<MockLanguagePack>();
    EXPECT_CALL(*mockLanguagePack, toProto(testing::_))
        .WillOnce(testing::Invoke([](st2138::LanguagePack&) {
            throw std::runtime_error("Internal error in toProto");
        }));
    
    // Replace the existing English language pack with our mock
    device_->addItem("en", mockLanguagePack.get());
    
    Device::ComponentLanguagePack pack;
    auto result = device_->getLanguagePack("en", pack);
    EXPECT_EQ(result.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(result.what()), "Internal error in toProto");
}

// 3.6: Error Case - Language Pack Get Unknown Error
TEST_F(DeviceTest, LanguagePack_Get_UnknownError) {
    // Create a mock language pack that throws unknown exception
    auto mockLanguagePack = std::make_shared<MockLanguagePack>();
    EXPECT_CALL(*mockLanguagePack, toProto(testing::_))
        .WillOnce(testing::Invoke([](st2138::LanguagePack&) {
            throw 42; // Throw an int (unknown exception type)
        }));
    
    // Replace the existing French language pack with our mock
    device_->addItem("fr", mockLanguagePack.get());
    
    Device::ComponentLanguagePack pack;
    auto result = device_->getLanguagePack("fr", pack);
    EXPECT_EQ(result.status, catena::StatusCode::UNKNOWN);
    EXPECT_EQ(std::string(result.what()), "Unknown error");
}

// --- Add Language Tests ---

// 3.7: Success Case - Language Pack Add
TEST_F(DeviceTest, LanguagePack_Add) {
    // Create a language pack payload for a new language
    st2138::AddLanguagePayload payload;
    payload.set_language("es");
    auto* languagePack = payload.mutable_language_pack();
    languagePack->set_name("Spanish");
    
    // Add language pack - should succeed with admin write permissions
    auto result = device_->addLanguage(payload, *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::OK);
}

// 3.8: Error Case - Language Pack Add Not Authorized
TEST_F(DeviceTest, LanguagePack_Add_NotAuthorized) {
    // Try to add a language pack with monitor permissions (should fail)
    st2138::AddLanguagePayload payload;
    payload.set_language("es");
    auto* languagePack = payload.mutable_language_pack();
    languagePack->set_name("Spanish");
    
    auto result = device_->addLanguage(payload, *monitorAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(result.what()), "Not authorized to add language");
}

// 3.9: Error Case - Language Pack Add Invalid
TEST_F(DeviceTest, LanguagePack_Add_Invalid) {
    st2138::AddLanguagePayload payload;
    payload.set_language(""); // Empty ID should cause INVALID_ARGUMENT
    auto* languagePack = payload.mutable_language_pack();
    languagePack->set_name("Spanish");
    
    auto result = device_->addLanguage(payload, *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(result.what()), "Invalid language pack");
}

// 3.10: Error Case - Language Pack Add Cannot Overwrite Shipped Language
TEST_F(DeviceTest, LanguagePack_Add_NoOverwrite) {
    // Try to add a language pack with the same ID as a shipped language pack
    st2138::AddLanguagePayload payload;
    payload.set_language("en");
    auto* languagePack = payload.mutable_language_pack();
    languagePack->set_name("English Override");
    
    auto result = device_->addLanguage(payload, *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(result.what()), "Cannot overwrite language pack shipped with device");
}

// --- Remove Language Tests ---

// 3.11: Success Case - Language Pack Removal
TEST_F(DeviceTest, LanguagePack_Remove) {
    // First add a language pack that can be removed
    st2138::AddLanguagePayload payload;
    payload.set_language("es");
    auto* languagePack = payload.mutable_language_pack();
    languagePack->set_name("Spanish");  

    // Add language pack - should succeed with admin write permissions
    auto result = device_->addLanguage(payload, *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::OK);

    // Remove language pack - should succeed with admin write permissions
    result = device_->removeLanguage("es", *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::OK);
}

// 3.12: Error Case - Language Pack Remove Not Authorized
TEST_F(DeviceTest, LanguagePack_Remove_NotAuthorized) {
    // Try to remove a language pack with monitor permissions (should fail)
    auto result = device_->removeLanguage("en", *monitorAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(result.what()), "Not authorized to delete language");
}

// 3.13: Error Case - Language Pack Remove Cannot Delete Shipped Language
TEST_F(DeviceTest, LanguagePack_Remove_CannotDeleteShippedLanguage) {
    // Try to remove a shipped language pack (should fail)
    auto result = device_->removeLanguage("en", *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(result.what()), "Cannot delete language pack shipped with device");
}

// 3.14: Error Case - Language Pack Remove Not Found
TEST_F(DeviceTest, LanguagePack_Remove_NotFound) {
    // Try to remove a language pack that doesn't exist
    auto result = device_->removeLanguage("nonexistent", *adminAuthz_);
    EXPECT_EQ(result.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(result.what()), "Language pack 'nonexistent' not found");
}

// ======== 4. Param/Command Tests ========

// --- Get Param String Tests ---

// 4.1: Success Case - Get Param with Valid String Path
TEST_F(DeviceTest, GetParam_StringSuccess) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    
    device_->addItem("testParam", mockParam.get());
    
    // Test getting the parameter
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("/testParam", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.1b: Success Case - Get Param with an fqoid that has no leading '/'
TEST_F(DeviceTest, GetParam_String_NoLeadingSlash) {
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);

    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));

    device_->addItem("testParam", mockParam.get());

    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("testParam", status, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.2: Error Case - Test Get Param with Empty String Path
TEST_F(DeviceTest, GetParam_String_EmptyPath) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Invalid json pointer ");
    EXPECT_EQ(result, nullptr);
}

// 4.3: Error Case - Test Get Param with String Path/Param Not Found
TEST_F(DeviceTest, GetParam_String_NotFound) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("/nonexistentParam", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(status.what()), "Param /nonexistentParam does not exist");
    EXPECT_EQ(result, nullptr);
}

// 4.4: Error Case - Test Get Param with Invalid Json Pointer (String)
TEST_F(DeviceTest, GetParam_String_InvalidJsonPointer) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("/invalid[", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(result, nullptr);
}

// 4.5: Error Case - Test Get Param Internal Error (String)
TEST_F(DeviceTest, GetParam_String_InternalError) {
    // Create a mock parameter that throws std::exception
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - admin token has st2138:adm:w scope
    static const std::string adminScope = Scopes().getForwardMap().at(Scopes_e::kAdmin);
    setupMockParam(*mockParam, "/errorParam", *mockDescriptor, false, 0, adminScope);
    
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([]() -> std::unique_ptr<IParam> {
            throw std::runtime_error("Internal error in copy");
        }));
    
    device_->addItem("errorParam", mockParam.get());
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("/errorParam", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Internal error in copy");
    EXPECT_EQ(result, nullptr);
}

// 4.6: Error Case - Test Get Param Unknown Error (String)
TEST_F(DeviceTest, GetParam_String_UnknownError) {
    // Create a mock parameter that throws unknown exception
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - admin token has st2138:adm:w scope
    static const std::string adminScope = Scopes().getForwardMap().at(Scopes_e::kAdmin);
    setupMockParam(*mockParam, "/unknownErrorParam", *mockDescriptor, false, 0, adminScope);
    
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([]() -> std::unique_ptr<IParam> {
            throw 42; // Throw an int (unknown exception type)
        }));
    
    device_->addItem("unknownErrorParam", mockParam.get());
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getParam("/unknownErrorParam", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::UNKNOWN);
    EXPECT_EQ(std::string(status.what()), "Unknown error");
    EXPECT_EQ(result, nullptr);
}

// --- Get Param Path Tests ---

// 4.7: Success Case - Get Param with Valid Path Object (Path)
TEST_F(DeviceTest, GetParam_Path) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    
    device_->addItem("testParam", mockParam.get());
    
    // Test getting the parameter using Path overload
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path("/testParam");
    auto result = device_->getParam(path, status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.8: Success Case - Get Param with Sub-path (Path)
TEST_F(DeviceTest, GetParam_SubPath) {
    // Create a mock parameter that supports sub-parameters
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    auto mockSubParam = std::make_unique<MockParam>();
    setupMockParam(*mockParam, "/parentParam", *mockDescriptor, false, 0, adminScope_);
    
    EXPECT_CALL(*mockParam, getParam(testing::_, testing::_, testing::_))
        .WillOnce(testing::Return(std::move(mockSubParam)));
    
    device_->addItem("parentParam", mockParam.get());
    
    // Test getting a sub-parameter using Path overload
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path("/parentParam/subParam");
    auto result = device_->getParam(path, status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.9: Error Case - Get Param with Invalid Json Pointer (Path)
TEST_F(DeviceTest, GetParam_Path_InvalidJsonPointer) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path(""); // Tests both empty and invalid json pointer
    auto result = device_->getParam(path, status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Invalid json pointer ");
    EXPECT_EQ(result, nullptr);
}

// 4.10: Error Case - Get Param with Path Not Found
TEST_F(DeviceTest, GetParam_Path_NotFound) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path("/invalid/path");
    auto result = device_->getParam(path, status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(status.what()), "Param /invalid/path does not exist");
    EXPECT_EQ(result, nullptr);
}

// 4.11: Error Case - Get Param Not Authorized (Path)
TEST_F(DeviceTest, GetParam_Path_NotAuthorized) {
    // Create a mock parameter that requires specific authorization
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/restrictedParam", *mockDescriptor, false, 0, adminScope_);
    
    // copy() should not be called since authorization will fail
    EXPECT_CALL(*mockParam, copy())
        .Times(0);
    
    device_->addItem("restrictedParam", mockParam.get());
    
    // Test with monitor authorization (should fail)
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path("/restrictedParam");
    auto result = device_->getParam(path, status, *monitorAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(std::string(status.what()), "Not authorized to read the param /restrictedParam");
    EXPECT_EQ(result, nullptr);
}

// 4.12: Error Case - Get Param with Non-String Front Element (Path)
TEST_F(DeviceTest, GetParam_Path_NonStringFrontElement) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    catena::common::Path path("/123"); // Path with numeric front element
    auto result = device_->getParam(path, status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Invalid json pointer /123");
    EXPECT_EQ(result, nullptr);
}

// --- Get Top Level Params Tests ---

// 4.13: Success Case - Get Top Level Params
TEST_F(DeviceTest, GetTopLevelParams) {
    // Create a single mock parameter that requires admin authorization
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/adminParam", *mockDescriptor, false, 0, adminScope_);
    
    // For shallow copy, create a new mock parameter that reuses the existing descriptor
    auto copiedMockParam = std::make_unique<MockParam>();
    setupMockParam(*copiedMockParam, "/adminParam", *mockDescriptor, false, 0, adminScope_);
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::move(copiedMockParam)));
    device_->addItem("adminParam", mockParam.get());
    
    // Test with monitor authorization (should get the fixture param with monitor scope)
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getTopLevelParams(status, *monitorAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_EQ(result.size(), 1); // The fixture param with monitor scope should be returned
    
    // Test with admin authorization (should get the param)
    status = catena::exception_with_status{"", catena::StatusCode::OK};
    result = device_->getTopLevelParams(status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_EQ(result.size(), 1); // The admin param should be returned
}

// 4.14: Error Case - Get Top Level Params with Exception
TEST_F(DeviceTest, GetTopLevelParams_Exception) {
    // Create a mock parameter that throws an exception during processing
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/exceptionParam", *mockDescriptor, false, 0, adminScope_);
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Invoke([]() -> std::unique_ptr<IParam> {
            throw catena::exception_with_status("Test exception", catena::StatusCode::INTERNAL);
        }));
    
    device_->addItem("exceptionParam", mockParam.get());
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getTopLevelParams(status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Test exception");
    EXPECT_TRUE(result.empty());
}

// --- Get Command Tests ---

// 4.15: Success Case - Get Command with Valid Path
TEST_F(DeviceTest, GetCommand) {
    // Create a mock command and add it to the device
    auto mockCommand = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockCommand, "/testCommand", *mockDescriptor, false, 0, adminScope_);
    
    // Setup expectations for command
    EXPECT_CALL(*mockDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockCommand, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    
    device_->addItem("testCommand", mockCommand.get());
    
    // Test getting the command
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/testCommand", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.15b: Success Case - Get Command with an fqoid that has no leading '/'
TEST_F(DeviceTest, GetCommand_NoLeadingSlash) {
    auto mockCommand = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockCommand, "/testCommand", *mockDescriptor, false, 0, adminScope_);

    EXPECT_CALL(*mockDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockCommand, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));

    device_->addItem("testCommand", mockCommand.get());

    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("testCommand", status, *adminAuthz_);

    EXPECT_EQ(status.status, catena::StatusCode::OK);
    EXPECT_NE(result, nullptr);
}

// 4.16: Error Case - Get Command with Empty Path
TEST_F(DeviceTest, GetCommand_EmptyPath) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Invalid json pointer");
    EXPECT_EQ(result, nullptr);
}

// 4.17: Error Case - Get Command Not Found
TEST_F(DeviceTest, GetCommand_NotFound) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/nonexistentCommand", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::NOT_FOUND);
    EXPECT_EQ(std::string(status.what()), "Command not found: /nonexistentCommand");
    EXPECT_EQ(result, nullptr);
}

// 4.18: Error Case - Get Command With Read Authz.
TEST_F(DeviceTest, GetCommand_NoReadAuthz) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    // Create a mock command and add it to the device
    MockParam mockCommand;
    MockParamDescriptor mockDescriptor;
    setupMockParam(mockCommand, "/testCommand", mockDescriptor, false, 0, adminScope_);
    
    // Setup expectations for command
    EXPECT_CALL(mockDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    
    device_->addItem("testCommand", &mockCommand);
    
    // Test getting the command
    auto result = device_->getCommand("/testCommand", status, *monitorAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::PERMISSION_DENIED);
    EXPECT_EQ(result, nullptr);
}

// 4.19: Error Case - Get Command with Sub-commands (Unimplemented)
TEST_F(DeviceTest, GetCommand_SubCommandsUnimplemented) {
    // Create a mock command and add it to the device
    auto mockCommand = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockCommand, "/testCommand", *mockDescriptor, false, 0, adminScope_);
    
    // Setup expectations for command
    EXPECT_CALL(*mockDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    // copy() should not be called since this is not implemented
    EXPECT_CALL(*mockCommand, copy())
        .Times(0);
    
    device_->addItem("testCommand", mockCommand.get());
    
    // Test getting a sub-command (should fail)
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/testCommand/subcommand", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::UNIMPLEMENTED);
    EXPECT_EQ(std::string(status.what()), "sub-commands not implemented");
    EXPECT_EQ(result, nullptr);
}

// 4.20: Error Case - Get Command with Invalid Json Pointer
TEST_F(DeviceTest, GetCommand_InvalidJsonPointer) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/invalid[", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(result, nullptr);
}

// 4.21: Error Case - Get Command with Non-String Front Element
TEST_F(DeviceTest, GetCommand_NonStringFrontElement) {
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/123", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INVALID_ARGUMENT);
    EXPECT_EQ(std::string(status.what()), "Invalid json pointer");
    EXPECT_EQ(result, nullptr);
}

// 4.22: Error Case - Get Command with Exception
TEST_F(DeviceTest, GetCommand_Exception) {
    // Create a mock command that throws an exception
    auto mockCommand = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockCommand, "/exceptionCommand", *mockDescriptor, false, 0, adminScope_);
    
    // Setup expectations for command
    EXPECT_CALL(*mockDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockCommand, copy())
        .WillOnce(testing::Invoke([]() -> std::unique_ptr<IParam> {
            throw catena::exception_with_status("Command exception", catena::StatusCode::INTERNAL);
        }));
    
    device_->addItem("exceptionCommand", mockCommand.get());
    
    catena::exception_with_status status{"", catena::StatusCode::OK};
    auto result = device_->getCommand("/exceptionCommand", status, *adminAuthz_);
    
    EXPECT_EQ(status.status, catena::StatusCode::INTERNAL);
    EXPECT_EQ(std::string(status.what()), "Command exception");
    EXPECT_EQ(result, nullptr);
}

// ======== 5. toProto Tests ========

// --- Base Device toProto Tests ---

// 5.1 - Success Case: toProto with shallow vs deep serialization
TEST_F(DeviceTest, Device_ToProtoShallowVsDeep) {
    // Test shallow copy - should only serialize basic properties
    st2138::Device shallowProto;
    device_->toProto(shallowProto, *adminAuthz_, true); // shallow copy
    
    EXPECT_EQ(shallowProto.slot(), 1);
    EXPECT_EQ(shallowProto.detail_level(), st2138::Device_DetailLevel_FULL);
    EXPECT_TRUE(shallowProto.multi_set_enabled());
    EXPECT_TRUE(shallowProto.subscriptions());
    EXPECT_EQ(shallowProto.default_scope(), "admin");
    
    // Verify shallow copy does NOT serialize collections
    EXPECT_EQ(shallowProto.params_size(), 0);
    EXPECT_EQ(shallowProto.commands_size(), 0);
    EXPECT_EQ(shallowProto.constraints_size(), 0);
    EXPECT_EQ(shallowProto.menu_groups_size(), 0);
    EXPECT_EQ(shallowProto.language_packs().packs_size(), 0);
    
    // Test deep copy - should serialize everything
    st2138::Device deepProto;
    device_->toProto(deepProto, *adminAuthz_, false); // deep copy
    
    EXPECT_EQ(deepProto.slot(), 1);
    EXPECT_EQ(deepProto.detail_level(), st2138::Device_DetailLevel_FULL);
    EXPECT_TRUE(deepProto.multi_set_enabled());
    EXPECT_TRUE(deepProto.subscriptions());
    EXPECT_EQ(deepProto.default_scope(), "admin");
    
    // Verify deep copy DOES serialize collections (language packs from SetUp)
    EXPECT_EQ(deepProto.language_packs().packs_size(), 2);
    EXPECT_TRUE(deepProto.language_packs().packs().contains("en"));
    EXPECT_TRUE(deepProto.language_packs().packs().contains("fr"));
}

// 5.2 - Success Case: toProto with parameters serialization
TEST_F(DeviceTest, Device_ToProtoParams) {
    // Create mock parameters with different authorization requirements
    auto mockAuthorizedParam = std::make_shared<MockParam>();
    auto mockUnauthorizedParam = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - authorized param allows monitor access, unauthorized param requires admin
    setupMockParam(*mockAuthorizedParam, "/authorizedParam", *mockDescriptor1, false, 0, monitorScope_);
    setupMockParam(*mockUnauthorizedParam, "/unauthorizedParam", *mockDescriptor2, false, 0, adminScope_);
    
    // Set up expectations for shouldSendParam and toProto calls
    EXPECT_CALL(*mockAuthorizedParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor1));
    EXPECT_CALL(*mockUnauthorizedParam, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor2));
    
    // Only the authorized param should be serialized with monitor authorization
    EXPECT_CALL(*mockAuthorizedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::INT32);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    EXPECT_CALL(*mockUnauthorizedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .Times(0); // Should not be called
    
    device_->addItem("authorizedParam", mockAuthorizedParam.get());
    device_->addItem("unauthorizedParam", mockUnauthorizedParam.get());
    
    // Test with monitor authorization - should only serialize authorized parameters
    st2138::Device proto;
    device_->toProto(proto, *monitorAuthz_, false);
    
    // Verify only authorized parameters were serialized
    EXPECT_EQ(proto.params_size(), 2); // +1 for minimal set param
    EXPECT_TRUE(proto.params().contains("authorizedParam"));
    EXPECT_FALSE(proto.params().contains("unauthorizedParam"));
    EXPECT_EQ(proto.params().at("authorizedParam").type(), st2138::ParamType::INT32);
}

// 5.3 - Success Case: toProto with commands serialization
TEST_F(DeviceTest, Device_ToProtoCommands) {
    // Create mock commands and add them to the device
    auto mockCommand1 = std::make_shared<MockParam>();
    auto mockCommand2 = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    
    setupMockParam(*mockCommand1, "/command1", *mockDescriptor1, false, 0, adminScope_);
    setupMockParam(*mockCommand2, "/command2", *mockDescriptor2, false, 0, adminScope_);
    
    // Set up expectations for shouldSendParam and toProto calls
    EXPECT_CALL(*mockCommand1, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor1));
    EXPECT_CALL(*mockCommand2, getDescriptor())
        .WillRepeatedly(testing::ReturnRef(*mockDescriptor2));
    
    // Override isCommand to return true for commands
    EXPECT_CALL(*mockDescriptor1, isCommand())
        .WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockDescriptor2, isCommand())
        .WillRepeatedly(testing::Return(true));
    
    EXPECT_CALL(*mockCommand1, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::INT32);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    EXPECT_CALL(*mockCommand2, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::STRING);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    
    device_->addItem("command1", mockCommand1.get());
    device_->addItem("command2", mockCommand2.get());
    
    st2138::Device proto;
    device_->toProto(proto, *adminAuthz_, false);
    
    // Verify commands were serialized
    EXPECT_EQ(proto.commands_size(), 2);
    EXPECT_TRUE(proto.commands().contains("command1"));
    EXPECT_TRUE(proto.commands().contains("command2"));
    EXPECT_EQ(proto.commands().at("command1").type(), st2138::ParamType::INT32);
    EXPECT_EQ(proto.commands().at("command2").type(), st2138::ParamType::STRING);
}

// 5.4 - Success Case: toProto with constraints serialization
TEST_F(DeviceTest, Device_ToProtoConstraints) {
    // Create mock constraints and add them to the device
    auto mockConstraint1 = std::make_shared<MockConstraint>();
    auto mockConstraint2 = std::make_shared<MockConstraint>();
    
    EXPECT_CALL(*mockConstraint1, toProto(testing::An<st2138::Constraint&>()))
        .WillOnce(testing::Invoke([](st2138::Constraint& constraint) {
            constraint.set_ref_oid("constraint1");
        }));
    EXPECT_CALL(*mockConstraint2, toProto(testing::An<st2138::Constraint&>()))
        .WillOnce(testing::Invoke([](st2138::Constraint& constraint) {
            constraint.set_ref_oid("constraint2");
        }));
    
    device_->addItem("constraint1", mockConstraint1.get());
    device_->addItem("constraint2", mockConstraint2.get());
    
    st2138::Device proto;
    device_->toProto(proto, *adminAuthz_, false);
    
    // Verify constraints were serialized
    EXPECT_EQ(proto.constraints_size(), 2);
    EXPECT_TRUE(proto.constraints().contains("constraint1"));
    EXPECT_TRUE(proto.constraints().contains("constraint2"));
    EXPECT_EQ(proto.constraints().at("constraint1").ref_oid(), "constraint1");
    EXPECT_EQ(proto.constraints().at("constraint2").ref_oid(), "constraint2");
}

// 5.5 - Success Case: toProto with language packs serialization
TEST_F(DeviceTest, Device_ToProtoLanguagePacks) {
    // Language packs are already set up in SetUp()
    st2138::Device proto;
    device_->toProto(proto, *adminAuthz_, false);
    
    // Verify language packs were serialized
    EXPECT_EQ(proto.language_packs().packs_size(), 2);
    EXPECT_TRUE(proto.language_packs().packs().contains("en"));
    EXPECT_TRUE(proto.language_packs().packs().contains("fr"));
    EXPECT_EQ(proto.language_packs().packs().at("en").name(), "English");
    EXPECT_EQ(proto.language_packs().packs().at("fr").name(), "French");
}

// 5.6 - Success Case: toProto with menu groups serialization
TEST_F(DeviceTest, Device_ToProtoMenuGroups) {
    // Create mock menu groups and add them to the device
    auto mockMenuGroup1 = std::make_shared<MockMenuGroup>();
    auto mockMenuGroup2 = std::make_shared<MockMenuGroup>();
    
    EXPECT_CALL(*mockMenuGroup1, toProto(testing::An<st2138::MenuGroup&>(), false))
        .WillOnce(testing::Invoke([](st2138::MenuGroup& menuGroup, bool shallow) {
            auto* name = menuGroup.mutable_name();
            name->mutable_display_strings()->insert({"en", "Menu Group 1"});
        }));
    EXPECT_CALL(*mockMenuGroup2, toProto(testing::An<st2138::MenuGroup&>(), false))
        .WillOnce(testing::Invoke([](st2138::MenuGroup& menuGroup, bool shallow) {
            auto* name = menuGroup.mutable_name();
            name->mutable_display_strings()->insert({"en", "Menu Group 2"});
        }));
    
    device_->addItem("menuGroup1", mockMenuGroup1.get());
    device_->addItem("menuGroup2", mockMenuGroup2.get());
    
    st2138::Device proto;
    device_->toProto(proto, *adminAuthz_, false);
    
    // Verify menu groups were serialized
    EXPECT_EQ(proto.menu_groups_size(), 2);
    EXPECT_TRUE(proto.menu_groups().contains("menuGroup1"));
    EXPECT_TRUE(proto.menu_groups().contains("menuGroup2"));
    EXPECT_EQ(proto.menu_groups().at("menuGroup1").name().display_strings().at("en"), "Menu Group 1");
    EXPECT_EQ(proto.menu_groups().at("menuGroup2").name().display_strings().at("en"), "Menu Group 2");
}

// 5.7 - Success Case: toProto with minimal detail level (should skip constraints, language packs, menu groups)
TEST_F(DeviceTest, Device_ToProtoMinimal) {
    // Create a device with minimal detail level
    auto minimalDevice = std::make_unique<Device>(
        2,  // slot
        st2138::Device_DetailLevel_MINIMAL,  // detail_level
        std::vector<std::string>{"admin"},  // access_scopes
        "admin",  // default_scope
        true,  // multi_set_enabled
        true   // subscriptions
    );
    
    // Add some constraints, language packs, and menu groups
    auto mockConstraint = std::make_shared<MockConstraint>();
    auto mockMenuGroup = std::make_shared<MockMenuGroup>();
    
    // These should NOT be called because of minimal detail level
    EXPECT_CALL(*mockConstraint, toProto(testing::_))
        .Times(0);
    EXPECT_CALL(*mockMenuGroup, toProto(testing::_, false))
        .Times(0);
    
    minimalDevice->addItem("constraint1", mockConstraint.get());
    minimalDevice->addItem("menuGroup1", mockMenuGroup.get());
    
    st2138::Device proto;
    minimalDevice->toProto(proto, *adminAuthz_, false);
    
    // Verify basic properties are still serialized
    EXPECT_EQ(proto.slot(), 2);
    EXPECT_EQ(proto.detail_level(), st2138::Device_DetailLevel_MINIMAL);
    EXPECT_TRUE(proto.multi_set_enabled());
    EXPECT_TRUE(proto.subscriptions());
    EXPECT_EQ(proto.default_scope(), "admin");
    
    // Verify constraints and menu groups were NOT serialized
    EXPECT_EQ(proto.constraints_size(), 0);
    EXPECT_EQ(proto.menu_groups_size(), 0);
}

// --- toProto Language Tests ---

// 5.8 - Success Case: toProto with LanguagePacks serialization
TEST_F(DeviceTest, LanguagePacks_ToProto) {
    // Language packs are already set up in SetUp() with English and French
    st2138::LanguagePacks packs;
    device_->toProto(packs);
    
    // Verify language packs were serialized correctly
    EXPECT_EQ(packs.packs_size(), 2);
    EXPECT_TRUE(packs.packs().contains("en"));
    EXPECT_TRUE(packs.packs().contains("fr"));
    
    // Verify the content of each pack
    EXPECT_EQ(packs.packs().at("en").name(), "en");
    EXPECT_EQ(packs.packs().at("fr").name(), "fr");
    
    // Verify words were copied correctly (from SetUp initialization)
    EXPECT_EQ(packs.packs().at("en").words_size(), 3); // greeting, parting, welcome
    EXPECT_EQ(packs.packs().at("fr").words_size(), 3); // greeting, parting, welcome
    
    // Verify specific words are present
    EXPECT_TRUE(packs.packs().at("en").words().contains("greeting"));
    EXPECT_TRUE(packs.packs().at("en").words().contains("parting"));
    EXPECT_TRUE(packs.packs().at("en").words().contains("welcome"));
    EXPECT_TRUE(packs.packs().at("fr").words().contains("greeting"));
    EXPECT_TRUE(packs.packs().at("fr").words().contains("parting"));
    EXPECT_TRUE(packs.packs().at("fr").words().contains("welcome"));
}

// 5.9 - Success Case: toProto with LanguageList serialization
TEST_F(DeviceTest, LanguageList_ToProto) {
    // Language packs are already set up in SetUp() with English and French
    st2138::LanguageList list;
    device_->toProto(list);
    
    // Verify language list was serialized correctly
    EXPECT_EQ(list.languages_size(), 2);
    
    // Check that both languages are present (order may vary)
    bool foundEnglish = false;
    bool foundFrench = false;
    
    for (int i = 0; i < list.languages_size(); ++i) {
        if (list.languages(i) == "en") {
            foundEnglish = true;
        } else if (list.languages(i) == "fr") {
            foundFrench = true;
        }
    }
    
    EXPECT_TRUE(foundEnglish);
    EXPECT_TRUE(foundFrench);
}

// 5.10 - Success Case: toProto with language serialization (empty device)
TEST_F(DeviceTest, Language_ToProtoEmpty) {
    // Create a device with no language packs
    auto emptyDevice = std::make_unique<Device>(
        10,  // slot
        st2138::Device_DetailLevel_FULL,  // detail_level
        std::vector<std::string>{"admin"},  // access_scopes
        "admin",  // default_scope
        true,  // multi_set_enabled
        true   // subscriptions
    );
    
    // Test LanguagePacks serialization with empty device
    st2138::LanguagePacks packs;
    emptyDevice->toProto(packs);
    EXPECT_EQ(packs.packs_size(), 0);
    
    // Test LanguageList serialization with empty device
    st2138::LanguageList list;
    emptyDevice->toProto(list);
    EXPECT_EQ(list.languages_size(), 0);
}

// ==== 6. Device Serializer Tests ====

// 6.1: Success Case - Get Device Serializer with Parameters
TEST_F(DeviceTest, GetDeviceSerializer_Parameters) {
    // Create mock parameters with different authorization requirements
    auto mockAuthorizedParam = std::make_shared<MockParam>();
    auto mockUnauthorizedParam = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - authorized param allows monitor access, unauthorized param requires admin
    setupMockParam(*mockAuthorizedParam, "/authorizedParam", *mockDescriptor1, false, 0, monitorScope_);
    setupMockParam(*mockUnauthorizedParam, "/unauthorizedParam", *mockDescriptor2, false, 0, adminScope_);
    
    // Set up expectations for descriptors
    EXPECT_CALL(*mockDescriptor1, minimalSet())
        .WillRepeatedly(testing::Return(false));
    EXPECT_CALL(*mockDescriptor2, minimalSet())
        .WillRepeatedly(testing::Return(false));
    
    // Only the authorized param should be serialized with monitor authorization
    EXPECT_CALL(*mockAuthorizedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::INT32);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    EXPECT_CALL(*mockUnauthorizedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .Times(0); // Should not be called
    
    device_->addItem("authorizedParam", mockAuthorizedParam.get());
    device_->addItem("unauthorizedParam", mockUnauthorizedParam.get());
    
    // Create empty subscribed OIDs set - FULL detail level should include all components
    std::set<std::string> subscribedOids = {};
    
    // Get device serializer with monitor authorization
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundAuthorizedParam = false;
    bool foundUnauthorizedParam = false;
    bool foundMinimalSetParam = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;
        
        // First component should be device info
        if (componentCount == 1) {
            EXPECT_TRUE(component.has_device());
            EXPECT_EQ(component.device().slot(), 1);
        }
        
        // Check for parameters
        if (component.has_param()) {
            const std::string& oid = component.param().oid();
            foundAuthorizedParam |= (oid == "authorizedParam");
            foundUnauthorizedParam |= (oid == "unauthorizedParam");
            foundMinimalSetParam |= (oid == "minimalSetParam");
        }
    }
    
    // Should have: device info (1) + authorized parameter (1) + minimal set param (1) + language packs from SetUp (2) = 5
    EXPECT_EQ(componentCount, 5);
    EXPECT_TRUE(foundAuthorizedParam);
    EXPECT_FALSE(foundUnauthorizedParam);
    EXPECT_TRUE(foundMinimalSetParam);
}

// 6.2: Success Case - Get Device Serializer with Commands
TEST_F(DeviceTest, GetDeviceSerializer_Commands) {
    // Create mock commands with different authorization requirements
    auto mockAuthorizedCommand = std::make_shared<MockParam>();
    auto mockUnauthorizedCommand = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - authorized command allows monitor access, unauthorized command requires admin
    setupMockParam(*mockAuthorizedCommand, "/authorizedCommand", *mockDescriptor1, false, 0, monitorScope_);
    setupMockParam(*mockUnauthorizedCommand, "/unauthorizedCommand", *mockDescriptor2, false, 0, adminScope_);
    
    // Override isCommand to return true for commands
    EXPECT_CALL(*mockDescriptor1, isCommand())
        .WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockDescriptor2, isCommand())
        .WillRepeatedly(testing::Return(true));
    
    // Only the authorized command should be serialized with monitor authorization
    EXPECT_CALL(*mockAuthorizedCommand, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::INT32);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    EXPECT_CALL(*mockUnauthorizedCommand, toProto(testing::An<st2138::Param&>(), testing::_))
        .Times(0); // Should not be called
    
    device_->addItem("authorizedCommand", mockAuthorizedCommand.get());
    device_->addItem("unauthorizedCommand", mockUnauthorizedCommand.get());
    
    // Create empty subscribed OIDs set (not needed for COMMANDS mode)
    std::set<std::string> subscribedOids = {};
    
    // Get device serializer with COMMANDS detail level
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_COMMANDS, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundAuthorizedCommand = false;
    bool foundUnauthorizedCommand = false;
    bool foundMinimalSetParam = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;
        
        // First component should be device info
        if (componentCount == 1) {
            EXPECT_TRUE(component.has_device());
            EXPECT_EQ(component.device().slot(), 1);
        }
        
        // Check for command components
        if (component.has_command()) {
            const std::string& oid = component.command().oid();
            foundAuthorizedCommand |= (oid == "authorizedCommand");
            foundUnauthorizedCommand |= (oid == "unauthorizedCommand");
        }
        
        // Check for minimal set parameter (should be included in all modes)
        if (component.has_param() && component.param().oid() == "minimalSetParam") {
            foundMinimalSetParam = true;
        }
    }
    
    // Should have: device info (1) + authorized command (1) = 2
    EXPECT_EQ(componentCount, 2);
    EXPECT_TRUE(foundAuthorizedCommand);
    EXPECT_FALSE(foundUnauthorizedCommand);
    EXPECT_FALSE(foundMinimalSetParam); // Minimal set should not be in commands mode
}

// 6.3: Success Case - Get Device Serializer with Subscriptions (+ Authorization Testing)
TEST_F(DeviceTest, GetDeviceSerializer_Subscriptions) {
    // Create mock parameters with different authorization characteristics
    auto mockAuthorizedSubscribedParam = std::make_shared<MockParam>();
    auto mockUnauthorizedSubscribedParam = std::make_shared<MockParam>();
    auto mockAuthorizedUnsubscribedParam = std::make_shared<MockParam>();
    auto mockDescriptor1 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor2 = std::make_shared<MockParamDescriptor>();
    auto mockDescriptor3 = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - authorized params allow monitor access, unauthorized params require admin
    setupMockParam(*mockAuthorizedSubscribedParam, "/authorizedSubscribedParam", *mockDescriptor1, false, 0, monitorScope_);
    setupMockParam(*mockUnauthorizedSubscribedParam, "/unauthorizedSubscribedParam", *mockDescriptor2, false, 0, adminScope_);
    setupMockParam(*mockAuthorizedUnsubscribedParam, "/authorizedUnsubscribedParam", *mockDescriptor3, false, 0, monitorScope_);
    
    // Set up expectations for descriptors (all non-minimal set)
    EXPECT_CALL(*mockDescriptor1, minimalSet())
        .WillRepeatedly(testing::Return(false));
    EXPECT_CALL(*mockDescriptor2, minimalSet())
        .WillRepeatedly(testing::Return(false));
    EXPECT_CALL(*mockDescriptor3, minimalSet())
        .WillRepeatedly(testing::Return(false));
    
    // Set up expectations for toProto calls
    EXPECT_CALL(*mockAuthorizedSubscribedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param& param, const IAuthorizer& authz) {
            param.set_type(st2138::ParamType::INT32);
            return catena::exception_with_status("", catena::StatusCode::OK);
        }));
    EXPECT_CALL(*mockUnauthorizedSubscribedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .Times(0); // Should not be called - unauthorized
    EXPECT_CALL(*mockAuthorizedUnsubscribedParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .Times(0); // Should not be called - unsubscribed
    
    device_->addItem("authorizedSubscribedParam", mockAuthorizedSubscribedParam.get());
    device_->addItem("unauthorizedSubscribedParam", mockUnauthorizedSubscribedParam.get());
    device_->addItem("authorizedUnsubscribedParam", mockAuthorizedUnsubscribedParam.get());
    
    // Create subscribed OIDs set with exact match
    std::set<std::string> subscribedOids = {"/authorizedSubscribedParam", "/unauthorizedSubscribedParam"};
    
    // Get device serializer with SUBSCRIPTIONS detail level and monitor authorization
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_SUBSCRIPTIONS, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundAuthorizedSubscribedParam = false;
    bool foundUnauthorizedSubscribedParam = false;
    bool foundAuthorizedUnsubscribedParam = false;
    bool foundMinimalSetParam = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;
        
        // First component should be device info
        if (componentCount == 1) {
            EXPECT_TRUE(component.has_device());
            EXPECT_EQ(component.device().slot(), 1);
        }
        
        // Check for parameters
        if (component.has_param()) {
            const std::string& oid = component.param().oid();
            foundAuthorizedSubscribedParam |= (oid == "authorizedSubscribedParam");
            foundUnauthorizedSubscribedParam |= (oid == "unauthorizedSubscribedParam");
            foundAuthorizedUnsubscribedParam |= (oid == "authorizedUnsubscribedParam");
            foundMinimalSetParam |= (oid == "minimalSetParam");
        }
    }
    
    // Should have: device info (1) + authorized subscribed param (1) + minimal set param (1) = 3
    EXPECT_EQ(componentCount, 3);
    EXPECT_TRUE(foundAuthorizedSubscribedParam);    // Subscribed + authorized
    EXPECT_FALSE(foundUnauthorizedSubscribedParam); // Subscribed but unauthorized
    EXPECT_FALSE(foundAuthorizedUnsubscribedParam); // Authorized but unsubscribed
    EXPECT_TRUE(foundMinimalSetParam);             // Minimal set (always included in subscriptions mode)
}

// 6.4: Error Case - Get Device Serializer with Subscriptions Disabled
TEST_F(DeviceTest, GetDeviceSerializer_SubscriptionsDisabled) {
    // Create a device with subscriptions disabled
    auto deviceDisabled = std::make_unique<Device>(
        1,  // slot
        st2138::Device_DetailLevel_FULL,  // detail_level
        std::vector<std::string>{"admin"},  // access_scopes
        "admin",  // default_scope
        true,  // multi_set_enabled
        false   // subscriptions - DISABLED
    );
    
    // Create empty subscribed OIDs set
    std::set<std::string> subscribedOids = {};
    
    // Should throw exception when trying to get serializer with SUBSCRIPTIONS detail level
    EXPECT_THROW({
        auto serializer = deviceDisabled->getComponentSerializer(*adminAuthz_, subscribedOids, st2138::Device_DetailLevel_SUBSCRIPTIONS, false);
    }, catena::exception_with_status);
    
    // Test the specific exception message and status
    try {
        auto serializer = deviceDisabled->getComponentSerializer(*adminAuthz_, subscribedOids, st2138::Device_DetailLevel_SUBSCRIPTIONS, false);
        FAIL() << "Expected exception was not thrown";
    } catch (const catena::exception_with_status& e) {
        EXPECT_EQ(e.status, catena::StatusCode::INVALID_ARGUMENT);
        EXPECT_EQ(std::string(e.what()), "Subscriptions are not enabled for this device");
    }
}

// 6.5: Success Case - Get Device Serializer with Menus
TEST_F(DeviceTest, GetDeviceSerializer_Menus) {
    // Create mock menu groups and add them to the device
    auto mockMenuGroup = std::make_shared<MockMenuGroup>();
    auto mockMenu = std::make_unique<MockMenu>();

    EXPECT_CALL(*mockMenuGroup, toProto(testing::An<st2138::MenuGroup&>(), true))
        .WillOnce(testing::Invoke([](st2138::MenuGroup& menuGroup, bool shallow) {
            auto* name = menuGroup.mutable_name();
            name->mutable_display_strings()->insert({"en", "Test Menu Group"});
        }));
    
    // Set up expectations for menu toProto
    EXPECT_CALL(*mockMenu, toProto(testing::An<st2138::Menu&>()))
        .WillOnce(testing::Invoke([](st2138::Menu& menu) {
            auto* name = menu.mutable_name();
            name->mutable_display_strings()->insert({"en", "Test Menu"});
        }));
    
    // Set up expectations for menu group
    static std::unordered_map<std::string, std::unique_ptr<IMenu>> menuMap;
    menuMap.clear();
    menuMap["testMenu"] = std::move(mockMenu);
    EXPECT_CALL(*mockMenuGroup, menus())
        .WillRepeatedly(testing::Return(&menuMap));
    
    device_->addItem("menuGroup", mockMenuGroup.get());
    
    // Create empty subscribed OIDs set - FULL detail level should include all components
    std::set<std::string> subscribedOids = {};
    
    // Get device serializer with FULL detail level
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundMenu = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;

        // First component should be device info with the menu group
        if (componentCount == 1) {
            EXPECT_TRUE(component.has_device());
            EXPECT_EQ(component.device().menu_groups_size(), 1);
            EXPECT_NO_THROW(component.device().menu_groups().at("menuGroup"));
        }
        
        // Check for menu component
        if (component.has_menu()) {
            foundMenu = true;
            EXPECT_EQ(component.menu().oid(), "menuGroup/testMenu");
        }
    }
    
    // Should have: device info (1) + menu (1) + minimal set param (1) + language packs from SetUp (2) = 5
    EXPECT_EQ(componentCount, 5);
    EXPECT_TRUE(foundMenu);
}

// 6.6: Success Case - Get Device Serializer with Language Packs
TEST_F(DeviceTest, GetDeviceSerializer_LanguagePacks) {
    // Create empty subscribed OIDs set - language packs should be included in FULL detail level
    std::set<std::string> subscribedOids = {};
    
    // Get device serializer with FULL detail level
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundEnglish = false;
    bool foundFrench = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;
        
        // Check for language pack components
        if (component.has_language_pack()) {
            const std::string& language = component.language_pack().language();
            foundEnglish |= (language == "en");
            foundFrench |= (language == "fr");
        }
    }
    
    // Should have: device info (1) + language packs (2) + minimal set param (1) = 4
    EXPECT_EQ(componentCount, 4);
    EXPECT_TRUE(foundEnglish);
    EXPECT_TRUE(foundFrench);
}

// 6.7: Success Case - Get Device Serializer with Constraints
TEST_F(DeviceTest, GetDeviceSerializer_Constraints) {
    // Create mock constraints and add them to the device
    auto mockConstraint = std::make_shared<MockConstraint>();
    
    // Set up expectations for constraint toProto
    EXPECT_CALL(*mockConstraint, toProto(testing::An<st2138::Constraint&>()))
        .WillOnce(testing::Invoke([](st2138::Constraint& constraint) {
            constraint.set_ref_oid("testConstraint");
        }));
    
    device_->addItem("testConstraint", mockConstraint.get());
    
    // Create empty subscribed OIDs set - FULL detail level should include all components
    std::set<std::string> subscribedOids = {};
    
    // Get device serializer with FULL detail level
    auto serializer = device_->getDeviceSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    
    // Test that we can iterate through components
    int componentCount = 0;
    bool foundConstraint = false;
    
    while (serializer.hasMore()) {
        auto component = serializer.getNext();
        componentCount++;
        
        // Check for constraint component
        if (component.has_shared_constraint()) {
            foundConstraint = true;
            EXPECT_EQ(component.shared_constraint().oid(), "testConstraint");
        }
    }
    
    // Should have: device info (1) + constraint (1) + minimal set param (1) + language packs from SetUp (2) = 5
    EXPECT_EQ(componentCount, 5);
    EXPECT_TRUE(foundConstraint);
}

// 6.8: Error Case - Unhandled Exception
TEST_F(DeviceTest, UnhandledException) {
    // Create a mock descriptor for the exception-throwing parameter
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    EXPECT_CALL(*mockDescriptor, minimalSet()).WillRepeatedly(testing::Return(true));
    EXPECT_CALL(*mockDescriptor, isCommand()).WillRepeatedly(testing::Return(false));
    mockDescriptors_.push_back(mockDescriptor);
    
    // Create a mock parameter that throws an exception in toProto
    auto mockParam = std::make_unique<MockParam>();
    setupMockParam(*mockParam, "/exceptionParam", *mockDescriptor);
    
    // Override toProto to throw an exception
    EXPECT_CALL(*mockParam, toProto(testing::An<st2138::Param&>(), testing::_))
        .WillOnce(testing::Invoke([](st2138::Param&, const IAuthorizer&) -> catena::exception_with_status {
            throw std::runtime_error("Test exception from toProto");
        }));
    
    // Add the parameter to the device
    device_->addItem("exceptionParam", mockParam.get());
    
    // Keep the parameter alive
    mockParams_.push_back(std::move(mockParam));

    // Create a serializer that will encounter the exception during execution
    std::set<std::string> subscribedOids = {};
    auto serializer = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);

    // The first call to getNext should work (returns device info)
    EXPECT_TRUE(serializer->hasMore());
    auto component = serializer->getNext();
    EXPECT_TRUE(component.has_device());

    // The second call should return the first language pack
    EXPECT_TRUE(serializer->hasMore());
    component = serializer->getNext();
    EXPECT_TRUE(component.has_language_pack());

    // The third call should return the second language pack
    EXPECT_TRUE(serializer->hasMore());
    component = serializer->getNext();
    EXPECT_TRUE(component.has_language_pack());

    // The fourth call should encounter exception during parameter serialization, triggering unhandled exception
    EXPECT_TRUE(serializer->hasMore());    
    // When getNext is called, it should rethrow the exception that was caught by unhandled_exception
    try {
        serializer->getNext();
        FAIL() << "Expected std::runtime_error to be thrown";
    } catch (const std::runtime_error& e) {
        EXPECT_STREQ(e.what(), "Test exception from toProto");
    }
}

// ==== 7. Helper Function Tests ====

// 7.1: Success Case - Test Get Next method
TEST_F(DeviceTest, GetNext) {
    // Create a simple serializer to test getNext with FULL detail level
    std::set<std::string> subscribedOids = {};
    auto serializer = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    
    // Test that getNext returns components when hasMore is true
    EXPECT_TRUE(serializer->hasMore());
    auto component = serializer->getNext();
    EXPECT_TRUE(component.has_device());
    EXPECT_EQ(component.device().slot(), 1);
    
    // Test that we can get multiple components
    int componentCount = 0;
    while (serializer->hasMore()) {
        component = serializer->getNext();
        componentCount++;
    }
    
    // Should have 2 language packs from SetUp + 1 minimal set param from fixture
    // Note: The device component is returned at the end (in getDeviceSerializer)
    EXPECT_EQ(componentCount, 3);
}

// 7.2: Success Case - Test Get Component Serializer factory method
TEST_F(DeviceTest, GetComponentSerializer) {
    // Create empty subscribed OIDs set - FULL detail level should include all components
    std::set<std::string> subscribedOids = {};
    // Test shallow copy
    auto serializer0 = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, true);
    EXPECT_NE(serializer0, nullptr);
    // Test different detail levels
    auto serializer1 = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_FULL, false);
    EXPECT_NE(serializer1, nullptr);
    auto serializer2 = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_COMMANDS, false);
    EXPECT_NE(serializer2, nullptr);
    auto serializer3 = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_SUBSCRIPTIONS, false);
    EXPECT_NE(serializer3, nullptr);
    auto serializer4 = device_->getComponentSerializer(*monitorAuthz_, subscribedOids, st2138::Device_DetailLevel_NONE, false);
    EXPECT_NE(serializer4, nullptr);
    // Test with empty subscriptions
    std::set<std::string> emptySubscribedOids = {};
    auto serializer5 = device_->getComponentSerializer(*monitorAuthz_, emptySubscribedOids, st2138::Device_DetailLevel_FULL, false);
    EXPECT_NE(serializer5, nullptr);
}

// 7.3: Success Case - shouldSendParam functionality
TEST_F(DeviceTest, ShouldSendParam) {
    // Create mock parameters with different characteristics
    auto mockParam = std::make_shared<MockParam>();
    auto mockCommand = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    auto mockCommandDescriptor = std::make_shared<MockParamDescriptor>();
    
    // Set up authorization - use monitor scope for monitor authorization
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, monitorScope_);
    setupMockParam(*mockCommand, "/testCommand", *mockCommandDescriptor, false, 0, monitorScope_);
    
    // Set up expectations for descriptors
    EXPECT_CALL(*mockDescriptor, minimalSet())
        .WillRepeatedly(testing::Return(false));
    EXPECT_CALL(*mockCommandDescriptor, isCommand())
        .WillRepeatedly(testing::Return(true));
    
    // Test different detail levels with the same parameters
    device_->detail_level(st2138::Device_DetailLevel_FULL); // FULL should send all
    EXPECT_TRUE(device_->shouldSendParam(*mockParam, false, *monitorAuthz_)); 
    EXPECT_TRUE(device_->shouldSendParam(*mockCommand, false, *monitorAuthz_));
    EXPECT_TRUE(device_->shouldSendParam(*mockParams_[0], false, *monitorAuthz_)); // fixture minimal set param

    device_->detail_level(st2138::Device_DetailLevel_COMMANDS); // COMMANDS should send commands
    EXPECT_FALSE(device_->shouldSendParam(*mockParam, false, *monitorAuthz_)); // not a command
    EXPECT_TRUE(device_->shouldSendParam(*mockCommand, false, *monitorAuthz_)); // is a command

    device_->detail_level(st2138::Device_DetailLevel_MINIMAL); // MINIMAL should send minimal
    EXPECT_FALSE(device_->shouldSendParam(*mockParam, false, *monitorAuthz_)); // not minimal
    EXPECT_TRUE(device_->shouldSendParam(*mockParams_[0], false, *monitorAuthz_)); // fixture minimal set param

    device_->detail_level(st2138::Device_DetailLevel_SUBSCRIPTIONS); // SUBSCRIPTIONS should send subscribed
    EXPECT_FALSE(device_->shouldSendParam(*mockParam, false, *monitorAuthz_)); // not subscribed, not minimal
    EXPECT_TRUE(device_->shouldSendParam(*mockParam, true, *monitorAuthz_)); // subscribed
    EXPECT_TRUE(device_->shouldSendParam(*mockParams_[0], false, *monitorAuthz_)); // fixture minimal set param

    device_->detail_level(st2138::Device_DetailLevel_NONE); // NONE should send nothing
    EXPECT_FALSE(device_->shouldSendParam(*mockParam, false, *monitorAuthz_));
    EXPECT_FALSE(device_->shouldSendParam(*mockCommand, false, *monitorAuthz_));
    EXPECT_FALSE(device_->shouldSendParam(*mockParams_[0], false, *monitorAuthz_)); // fixture minimal set param
}

// ==== 8. Additional Header File Tests ====

// 8.1: Success Case - Test slot
TEST_F(DeviceTest, Slot) {
    // Test setting and getting the slot
    device_->slot(1);
    EXPECT_EQ(device_->slot(), 1);
    device_->slot(0);
    EXPECT_EQ(device_->slot(), 0);
}

// 8.2: Success Case - Test mutex
TEST_F(DeviceTest, Mutex) {
    auto& mutex = device_->mutex();
    // Test that the mutex is usable by attempting to lock it
    std::lock_guard<std::mutex> lock(mutex);
    EXPECT_TRUE(true); // If we get here, the mutex works
}

// 8.3: Success Case - Test default_max_length
TEST_F(DeviceTest, DefaultMaxLength) {
    EXPECT_EQ(device_->default_max_length(), 1024);
}

// 8.4: Success Case - Test default_total_length
TEST_F(DeviceTest, DefaultTotalLength) {
    EXPECT_EQ(device_->default_total_length(), 1024);
}

// 8.5: Success Case - Test set_default_max_length
TEST_F(DeviceTest, SetDefaultMaxLength) {
    device_->set_default_max_length(2048);
    EXPECT_EQ(device_->default_max_length(), 2048);
}

// 8.6: Success Case - Test set_default_total_length
TEST_F(DeviceTest, SetDefaultTotalLength) {
    device_->set_default_total_length(2048);
    EXPECT_EQ(device_->default_total_length(), 2048);
}

// ==== 9. Device Signal Tests ====

// 9.1: Success Case - Test getValueSetByClient
TEST_F(DeviceTest, GetValueSetByClient) {
    // Test that the signal is valid and usable
    auto& signal = device_->getValueSetByClient();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// 9.2: Success Case - Test getLanguageAddedPushUpdate
TEST_F(DeviceTest, GetLanguageAddedPushUpdate) {
    // Test that the signal is valid and usable
    auto& signal = device_->getLanguageAddedPushUpdate();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// 9.3: Success Case - Test getValueSetByServer
TEST_F(DeviceTest, GetValueSetByServer) {
    // Test that the signal is valid and usable
    auto& signal = device_->getValueSetByServer();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// 9.4: Success Case - Test getDownloadAssetRequest
TEST_F(DeviceTest, GetDownloadAssetRequest) {
    // Test that the signal is valid and usable
    auto& signal = device_->getDownloadAssetRequest();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// 9.5: Success Case - Test getUploadAssetRequest
TEST_F(DeviceTest, GetUploadAssetRequest) {
    // Test that the signal is valid and usable
    auto& signal = device_->getUploadAssetRequest();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// 9.6: Success Case - Test getDeleteAssetRequest
TEST_F(DeviceTest, GetDeleteAssetRequest) {
    // Test that the signal is valid and usable
    auto& signal = device_->getDeleteAssetRequest();
    // Test that the signal is not blocked (default state)
    EXPECT_FALSE(signal.blocked());
}

// ==== Device Heartbeat Tests ====

// cover the getter and setter for heartbeat param
TEST_F(DeviceTest, GetHeartbeatParam) {
    std::string paramName = "/testParam";
    EXPECT_NO_THROW(device_->setHeartbeatParam(paramName));
    EXPECT_EQ(device_->getHeartbeatParam(), paramName);
}

// test send heartbeat emits a value set by server signal
TEST_F(DeviceTest, SendHeartbeat) {
    bool signalEmitted = false;
    auto connection = device_->getValueSetByServer().connect(
        [&signalEmitted](const std::string& oid, const IParam* p){ signalEmitted = true; });

    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    // getParam (called by sendHeartbeat) uses copy, so we need to set that expectation
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    device_->sendHeartbeat();

    EXPECT_TRUE(signalEmitted);
}

TEST_F(DeviceTest, SendHeartbeatNoParam) {
    bool signalEmitted = false;
    auto connection = device_->getValueSetByServer().connect(
        [&signalEmitted](const std::string& oid, const IParam* p){ signalEmitted = true; });

    // No heartbeat param set, so sending heartbeat should not emit signal
    EXPECT_THAT([&](){ device_->sendHeartbeat(); }, 
        testing::Throws<catena::exception_with_status>(
            testing::Field("status", &catena::exception_with_status::status,
                // make sure its not the uninitialized error
                testing::Ne(catena::StatusCode::UNKNOWN)
            )
        )
    );

    EXPECT_FALSE(signalEmitted);
}

TEST_F(DeviceTest, SendHeartbeatParamNotFound) {
    bool signalEmitted = false;
    auto connection = device_->getValueSetByServer().connect(
        [&signalEmitted](const std::string& oid, const IParam* p){ signalEmitted = true; });

    // Heartbeat param set to a non-existent param, so sending heartbeat should throw
    device_->setHeartbeatParam("/nonExistentParam");
    EXPECT_THAT([&](){ device_->sendHeartbeat(); }, 
        testing::Throws<catena::exception_with_status>(
            testing::Field("status", &catena::exception_with_status::status,
                // make sure its not the uninitialized error
                testing::Ne(catena::StatusCode::UNKNOWN)
            )
        )
    );

    EXPECT_FALSE(signalEmitted);
}

TEST_F(DeviceTest, SendHeartbeatEmitThrows) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    // getParam (called by sendHeartbeat) uses copy, so we need to set that expectation
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    // Connect to the signal and have the slot throw an exception
    auto connection = device_->getValueSetByServer().connect(
        [](const std::string& oid, const IParam* p){ throw std::runtime_error("test_exception"); });

    // Sending heartbeat should allow the exception to propagate
    EXPECT_THAT([&](){ device_->sendHeartbeat(); }, 
        testing::ThrowsMessage<std::runtime_error>(testing::Eq("test_exception")));
}

// mostly just for code coverage, since initHeartbeat is called by startHeartbeat
TEST_F(DeviceTest, InitHeartbeat) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    // getParam (called by sendHeartbeat) uses copy, so we need to set that expectation
    EXPECT_CALL(*mockParam, copy())
        .WillOnce(testing::Return(std::make_unique<MockParam>()));
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    // run the base classes initHeartbeat
    EXPECT_EQ(device_->getHeartbeat(), nullptr);
    device_->coverInitHeartbeat();
    EXPECT_NE(device_->getHeartbeat(), nullptr);
    // run it a second time to cover the already initialized case
    device_->coverInitHeartbeat();
    EXPECT_NE(device_->getHeartbeat(), nullptr);
    // and no errors or anything

    // connect to the value set by server signal to verify it works
    bool signalEmitted = false;
    auto connection = device_->getValueSetByServer().connect(
        [&signalEmitted](const std::string& oid, const IParam* p){ signalEmitted = true; });
    
    // fire the heartbeat to ensure it works
    device_->getHeartbeat()->getHeartbeatSignal().emit();
    EXPECT_TRUE(signalEmitted);
}

// test initializing the heartbeat and starting it
TEST_F(DeviceTest, StartHeartbeat) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    EXPECT_CALL(*device_->mockHeartbeat, start((int32_t)2222)).Times(1);

    // Start heartbeat
    device_->startHeartbeat(2222);

    // Since we cannot directly check private members, we assume if no exceptions were thrown, it worked
    EXPECT_NE(device_->getHeartbeat(), nullptr);
}

// test start Heartbeat with default interval
TEST_F(DeviceTest, StartHeartbeatDefaultInterval) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    EXPECT_CALL(*device_->mockHeartbeat, start((int32_t)5000)).Times(1);

    // Start heartbeat
    device_->startHeartbeat();

    // Since we cannot directly check private members, we assume if no exceptions were thrown, it worked
    EXPECT_NE(device_->getHeartbeat(), nullptr);
}


// test starting the heartbeat when it's already initialized
TEST_F(DeviceTest, StartHeartbeatAlreadyStarted) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    // simulate a started heartbeat by assigning a mock heartbeat instance
    EXPECT_EQ(device_->getHeartbeat(), nullptr);
    device_->initHeartbeat();
    EXPECT_NE(device_->getHeartbeat(), nullptr);
    // will still call start on the existing heartbeat
    EXPECT_CALL(*device_->mockHeartbeat, start((int32_t)3333)).Times(1);
    device_->startHeartbeat(3333);
    // should not clean up the heartbeat
    EXPECT_NE(device_->getHeartbeat(), nullptr);
}

// test stopping the heartbeat when it's started
TEST_F(DeviceTest, StopHeartbeat) {
    // Create a mock parameter and add it to the device
    auto mockParam = std::make_shared<MockParam>();
    auto mockDescriptor = std::make_shared<MockParamDescriptor>();
    setupMockParam(*mockParam, "/testParam", *mockDescriptor, false, 0, adminScope_);
    device_->addItem("testParam", mockParam.get());
    device_->setHeartbeatParam("/testParam");

    // simulate a started heartbeat by assigning a mock heartbeat instance
    EXPECT_EQ(device_->getHeartbeat(), nullptr);
    device_->initHeartbeat();
    EXPECT_NE(device_->getHeartbeat(), nullptr);
    // Expect the stop method to be called once
    EXPECT_CALL(*device_->mockHeartbeat, stop()).Times(1);
    // Stopping heartbeat when started should stop up the heartbeat
    device_->stopHeartbeat();
    // should not clean up the heartbeat
    EXPECT_NE(device_->getHeartbeat(), nullptr);
}

// test stopping the heartbeat when it's not started
TEST_F(DeviceTest, StopHeartbeatNotStarted) {
    // Stopping heartbeat when not started should not throw or crash
    device_->stopHeartbeat();
    // and the heartbeat should still be nullptr
    EXPECT_EQ(device_->getHeartbeat(), nullptr);
}