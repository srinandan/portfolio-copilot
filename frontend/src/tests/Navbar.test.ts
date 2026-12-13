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

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/vue';
import Navbar from '../components/layout/Navbar.vue';
import { createRouter, createWebHistory } from 'vue-router';
import { apiService } from '../services/api';
import { resetUserIdentity } from '../services/userIdentity';

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'dashboard', component: { template: '<div></div>' } },
    { path: '/onboarding', name: 'onboarding', component: { template: '<div></div>' } },
    { path: '/portfolio', name: 'portfolio', component: { template: '<div></div>' } },
    { path: '/spending', name: 'spending', component: { template: '<div></div>' } },
    { path: '/documents', name: 'documents', component: { template: '<div></div>' } },
    { path: '/profile', name: 'profile', component: { template: '<div></div>' } }
  ]
});

describe('Navbar.vue', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    resetUserIdentity();
    vi.spyOn(apiService, 'getMe').mockResolvedValue({
      first_name: 'Alex',
      full_name: 'Alex Mercer',
      email: 'alex@example.com',
      source: 'profile'
    });
  });

  afterEach(() => {
    cleanup();
  });

  it('renders brand title, navigation links, and user identity chip with email tooltip', async () => {
    render(Navbar, {
      global: {
        plugins: [router]
      }
    });

    expect(screen.getByText('Portfolio Copilot')).toBeDefined();
    expect(screen.getByText('Dashboard')).toBeDefined();
    expect(screen.getByText('Portfolio')).toBeDefined();
    expect(screen.getByText('Spending')).toBeDefined();
    expect(screen.getByText('Documents')).toBeDefined();
    expect(screen.getByText('Profile')).toBeDefined();

    await waitFor(() => {
      const chip = screen.getByTestId('navbar-user-chip');
      expect(chip.textContent).toContain('Alex');
      expect(chip.getAttribute('title')).toBe('Alex Mercer (alex@example.com)');
    });
  });

  it('hides the user chip when identity is anonymous', async () => {
    vi.spyOn(apiService, 'getMe').mockResolvedValue({
      first_name: '',
      source: 'anonymous'
    });

    render(Navbar, {
      global: {
        plugins: [router]
      }
    });

    await waitFor(() => {
      expect(screen.queryByTestId('navbar-user-chip')).toBeNull();
    });
  });

  it('does not display gateway status badge or profile photo', async () => {
    render(Navbar, {
      global: {
        plugins: [router]
      }
    });

    expect(screen.queryByTestId('gateway-status')).toBeNull();
    expect(screen.queryByAltText('Profile')).toBeNull();
  });

  it('toggles the mobile navigation drawer when the mobile menu button is clicked', async () => {
    render(Navbar, {
      global: {
        plugins: [router]
      }
    });

    expect(screen.queryByTestId('mobile-nav-drawer')).toBeNull();
    const toggle = screen.getByTestId('mobile-nav-toggle');
    await fireEvent.click(toggle);

    const drawer = screen.getByTestId('mobile-nav-drawer');
    expect(drawer.textContent).toContain('Dashboard');
    expect(drawer.textContent).toContain('Portfolio');
    expect(drawer.textContent).toContain('Profile');

    await fireEvent.click(toggle);
    expect(screen.queryByTestId('mobile-nav-drawer')).toBeNull();
  });
});
