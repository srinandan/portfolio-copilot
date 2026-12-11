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
