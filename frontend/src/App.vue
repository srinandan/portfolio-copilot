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
  <div class="min-h-screen bg-background text-on-background flex flex-col">
    <Navbar v-if="showNavbar" />
    <main
      :class="showNavbar ? 'pt-20 pb-16 px-4 md:px-8 max-w-7xl mx-auto w-full flex-1' : 'w-full flex-1'"
    >
      <router-view />
    </main>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import { useRoute } from 'vue-router';
import Navbar from './components/layout/Navbar.vue';

const route = useRoute();
// Onboarding renders its own dedicated fixed progress header.
const showNavbar = computed(() => route.path !== '/onboarding');
</script>
