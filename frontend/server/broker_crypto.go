// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"net/http"

	"portfolio-copilot/pkg/alpaca"
)

// BrokerCipher encrypts and decrypts per-user Alpaca paper credentials bound to userID.
type BrokerCipher = alpaca.BrokerCipher

// CloudKMSCipher uses Google Cloud KMS symmetric encryption with userID as AAD.
type CloudKMSCipher = alpaca.CloudKMSCipher

// NewCloudKMSCipher creates a CloudKMSCipher authenticated via Application Default Credentials.
var NewCloudKMSCipher = alpaca.NewCloudKMSCipher

var brokerCredAAD = alpaca.BrokerCredAAD

func newCloudKMSCipherWithClient(keyName, baseURL string, client *http.Client) (*CloudKMSCipher, error) {
	return alpaca.NewCloudKMSCipherWithClient(keyName, baseURL, client)
}
