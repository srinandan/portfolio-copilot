/**
 * Copyright 2026 Google LLC
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { ref } from 'vue';
import type { UserIdentity } from '../types';
import { apiService } from './api';

const EMPTY_IDENTITY: UserIdentity = {
  first_name: '',
  source: 'anonymous'
};

export const userIdentity = ref<UserIdentity>(EMPTY_IDENTITY);

let inFlight: Promise<UserIdentity> | null = null;
let loaded = false;

export async function loadUserIdentity(force = false): Promise<UserIdentity> {
  if (loaded && !force) {
    return userIdentity.value;
  }
  if (inFlight && !force) {
    return inFlight;
  }
  const request = apiService
    .getMe()
    .then((data) => {
      userIdentity.value = data || EMPTY_IDENTITY;
      loaded = true;
      return userIdentity.value;
    })
    .catch(() => {
      userIdentity.value = EMPTY_IDENTITY;
      return userIdentity.value;
    })
    .finally(() => {
      if (inFlight === request) {
        inFlight = null;
      }
    });
  inFlight = request;
  return request;
}

export function resetUserIdentity() {
  userIdentity.value = EMPTY_IDENTITY;
  inFlight = null;
  loaded = false;
}
