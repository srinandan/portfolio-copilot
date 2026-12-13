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

import { fileURLToPath, URL } from 'node:url';
import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export function resolveGatewayUrl(): string {
  if (process.env.VITE_GATEWAY_URL) {
    return process.env.VITE_GATEWAY_URL;
  }
  if (process.env.GATEWAY_URL) {
    return process.env.GATEWAY_URL;
  }
  const projectNumber = process.env.GOOGLE_CLOUD_PROJECT_NUMBER || process.env.PROJECT_NUMBER;
  const region = process.env.GOOGLE_CLOUD_REGION || process.env.REGION;
  if (projectNumber && region) {
    return `https://portfolio-copilot-gateway-${projectNumber}.${region}.run.app`;
  }
  return 'http://localhost:8080';
}

const gatewayTarget = resolveGatewayUrl();

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url))
    }
  },
  server: {
    port: 3000,
    proxy: {
      '/api': {
        target: gatewayTarget,
        changeOrigin: true,
        secure: false
      },
      '/health': {
        target: gatewayTarget,
        changeOrigin: true,
        secure: false
      }
    }
  }
});
