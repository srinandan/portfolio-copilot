<!--
 Copyright 2026 Google LLC

 Licensed under the Apache License, Version 2.0 (the "License");
 you may not use this file except in compliance with the License.
 You may obtain a copy of the License at

     http://www.apache.org/licenses/LICENSE-2.0

 Unless required by applicable law or agreed to in writing, software
 distributed under the License is distributed on an "AS IS" BASIS,
 WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 See the License for the specific language governing permissions and
 limitations under the License.
-->

<template>
  <header
    :class="[
      'fixed top-0 inset-x-0 z-50 bg-surface-container-lowest/95 backdrop-blur-md border-b transition-shadow duration-200 ease-desk',
      isScrolled ? 'border-outline-variant shadow-nav-scrolled' : 'border-outline-variant/80'
    ]"
  >
    <div class="max-w-7xl mx-auto h-16 px-4 md:px-8 flex items-center justify-between gap-md">
      <!-- Brand Masthead: bespoke geometric SVG mark + Newsreader wordmark -->
      <router-link
        to="/"
        class="flex items-center gap-2.5 shrink-0 group focus-visible:rounded-md"
        @click="mobileMenuOpen = false"
      >
        <svg
          class="w-7 h-7 shrink-0"
          viewBox="0 0 28 28"
          fill="none"
          xmlns="http://www.w3.org/2000/svg"
          aria-hidden="true"
        >
          <path
            d="M14 2.5L24 6.5V13.8C24 19.6 19.8 24.4 14 26C8.2 24.4 4 19.6 4 13.8V6.5L14 2.5Z"
            fill="#0F2342"
          />
          <path
            d="M8.75 16.75L12.25 13.25L15 15.75L19.5 10.75"
            stroke="#D1FAE5"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
          <path
            d="M16.5 10.75H19.5V13.75"
            stroke="#D1FAE5"
            stroke-width="2"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
        <span class="font-display text-brand font-semibold text-primary tracking-tight">
          Portfolio Copilot
        </span>
      </router-link>

      <!-- Single-line Desktop Navigation -->
      <nav aria-label="Primary navigation" class="hidden md:flex items-center gap-1 h-full">
        <router-link
          v-for="item in navItems"
          :key="item.path"
          :to="item.path"
          class="relative h-full inline-flex items-center px-3.5 font-sans text-body transition-colors duration-200 ease-desk"
          :class="[
            isActive(item.path)
              ? 'text-primary font-semibold'
              : 'text-on-surface-variant hover:text-on-surface font-medium'
          ]"
        >
          {{ item.name }}
          <span
            v-if="isActive(item.path)"
            class="absolute bottom-0 inset-x-3 h-[2px] bg-primary rounded-t-full"
            aria-hidden="true"
          ></span>
        </router-link>
      </nav>

      <!-- Right Slot: Subtle User Identity Chip (desktop) + Mobile Menu Toggle -->
      <div class="flex items-center gap-2 shrink-0">
        <router-link
          v-if="userFirstName"
          to="/profile"
          :title="userTooltip"
          class="hidden md:inline-flex items-center gap-2 pl-1.5 pr-3 py-1 rounded-full border border-outline-variant bg-surface-container-low/60 hover:bg-surface-container-low text-on-surface transition-colors duration-150 ease-desk"
          data-testid="navbar-user-chip"
        >
          <span
            class="w-6 h-6 rounded-full bg-primary text-on-primary font-sans text-meta font-semibold inline-flex items-center justify-center shrink-0"
            aria-hidden="true"
          >
            {{ userInitial }}
          </span>
          <span class="font-sans text-meta font-medium text-on-surface max-w-[14ch] truncate">
            {{ userFirstName }}
          </span>
        </router-link>

        <!-- Mobile Menu Toggle -->
        <button
          type="button"
          class="md:hidden inline-flex items-center justify-center w-10 h-10 rounded-md text-on-surface hover:bg-surface-container-low transition-colors duration-200 ease-desk"
          :aria-expanded="mobileMenuOpen"
          aria-label="Toggle navigation menu"
          data-testid="mobile-nav-toggle"
          @click="mobileMenuOpen = !mobileMenuOpen"
        >
          <span class="material-symbols-outlined text-[22px]" aria-hidden="true">
            {{ mobileMenuOpen ? 'close' : 'menu' }}
          </span>
        </button>
      </div>
    </div>

    <!-- Mobile Navigation Drawer -->
    <nav
      v-if="mobileMenuOpen"
      aria-label="Mobile navigation"
      class="md:hidden bg-surface-container-lowest border-t border-outline-variant px-4 py-2 flex flex-col divide-y divide-outline-variant/60"
      data-testid="mobile-nav-drawer"
    >
      <div
        v-if="userFirstName"
        class="py-2.5 px-2 flex items-center gap-2.5"
        data-testid="mobile-nav-user"
      >
        <span
          class="w-6 h-6 rounded-full bg-primary text-on-primary font-sans text-meta font-semibold inline-flex items-center justify-center shrink-0"
          aria-hidden="true"
        >
          {{ userInitial }}
        </span>
        <div class="min-w-0">
          <p class="font-sans text-meta font-semibold text-on-surface truncate">{{ userFirstName }}</p>
          <p v-if="userIdentity.email" class="font-sans text-meta text-on-surface-variant truncate">
            {{ userIdentity.email }}
          </p>
        </div>
      </div>
      <router-link
        v-for="item in navItems"
        :key="item.path"
        :to="item.path"
        class="py-3 px-2 font-sans text-body flex items-center justify-between transition-colors duration-200 ease-desk"
        :class="[
          isActive(item.path)
            ? 'text-primary font-semibold'
            : 'text-on-surface-variant hover:text-on-surface'
        ]"
        @click="mobileMenuOpen = false"
      >
        <span>{{ item.name }}</span>
        <span
          v-if="isActive(item.path)"
          class="w-1.5 h-1.5 rounded-full bg-primary"
          aria-hidden="true"
        ></span>
      </router-link>
    </nav>
  </header>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted } from 'vue';
import { useRoute } from 'vue-router';
import { userIdentity, loadUserIdentity } from '../../services/userIdentity';

const route = useRoute();
const mobileMenuOpen = ref(false);
const isScrolled = ref(false);

const userFirstName = computed(() => (userIdentity.value?.first_name || '').trim());
const userInitial = computed(() => (userFirstName.value ? userFirstName.value[0].toUpperCase() : ''));
const userTooltip = computed(() => {
  const email = userIdentity.value?.email?.trim();
  const fullName = userIdentity.value?.full_name?.trim();
  if (fullName && email) return `${fullName} (${email})`;
  return email || fullName || userFirstName.value;
});

const navItems = [
  { name: 'Dashboard', path: '/' },
  { name: 'Portfolio', path: '/portfolio' },
  { name: 'Spending', path: '/spending' },
  { name: 'Documents', path: '/documents' },
  { name: 'Profile', path: '/profile' }
];

function isActive(path: string): boolean {
  return route.path === path;
}

function onScroll() {
  isScrolled.value = window.scrollY > 8;
}

onMounted(() => {
  onScroll();
  window.addEventListener('scroll', onScroll, { passive: true });
  void loadUserIdentity();
});

onUnmounted(() => {
  window.removeEventListener('scroll', onScroll);
});
</script>
