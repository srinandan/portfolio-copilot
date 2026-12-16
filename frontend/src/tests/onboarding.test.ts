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

import { describe, it, expect } from 'vitest';
import { deriveRiskTolerance, getDefaultAllocationBands } from '../services/onboarding';

describe('Deterministic Risk Tolerance Derivation (SKILL.md §Risk tolerance)', () => {
  it('maps >= 15 years with hold/buy_more to aggressive', () => {
    expect(deriveRiskTolerance(15, 'hold')).toBe('aggressive');
    expect(deriveRiskTolerance(20, 'buy_more')).toBe('aggressive');
  });

  it('maps >= 7 years with hold/buy_more to moderate', () => {
    expect(deriveRiskTolerance(7, 'hold')).toBe('moderate');
    expect(deriveRiskTolerance(10, 'buy_more')).toBe('moderate');
  });

  it('maps any horizon with sell reaction to conservative', () => {
    expect(deriveRiskTolerance(30, 'sell')).toBe('conservative');
    expect(deriveRiskTolerance(10, 'sell')).toBe('conservative');
    expect(deriveRiskTolerance(3, 'sell')).toBe('conservative');
  });

  it('maps < 7 years with hold/buy_more to moderate', () => {
    expect(deriveRiskTolerance(5, 'hold')).toBe('moderate');
    expect(deriveRiskTolerance(2, 'buy_more')).toBe('moderate');
  });

  it('returns valid default allocation bands for all tiers', () => {
    const cons = getDefaultAllocationBands('conservative');
    expect(cons.map(b => b.asset_class)).toEqual(['Equity', 'Bonds', 'Cash']);
    expect(cons[0].target_percent).toBe(30);
    expect(cons[0].min_percent).toBe(20);
    expect(cons[0].max_percent).toBe(40);

    const mod = getDefaultAllocationBands('moderate');
    expect(mod.map(b => b.asset_class)).toEqual(['Equity', 'Bonds', 'Cash']);
    expect(mod[0].target_percent).toBe(60);
    expect(mod[0].min_percent).toBe(50);
    expect(mod[0].max_percent).toBe(70);

    const agg = getDefaultAllocationBands('aggressive');
    expect(agg.map(b => b.asset_class)).toEqual(['Equity', 'Bonds', 'Cash']);
    expect(agg[0].target_percent).toBe(85);
    expect(agg[0].min_percent).toBe(75);
    expect(agg[0].max_percent).toBe(95);
  });
});
