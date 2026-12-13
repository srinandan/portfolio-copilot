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
import { render, screen } from '@testing-library/vue';
import MarkdownContent from '../components/common/MarkdownContent.vue';
import { parseMarkdown } from '../services/markdown';

describe('MarkdownContent', () => {
  it('renders headings, bold, italic, inline code, nested bullet lists, and horizontal rules', () => {
    const sample = `**No — buying more AAPL is not recommended.** In fact, it leans toward **trimming** AAPL.

### 1. Portfolio & IPS Fit
* **Already Overweight Equities:** Your portfolio is **67.5% Equity**.
* **Valuation Verdict:** **Overvalued**
  * **Current Price:** $225.00 vs. **DCF Intrinsic Value:** $96.70
* **Risk Tolerance:** Your active IPS (\`ips_demo_001\`, v1) specifies moderate risk.

---
*Disclaimer: Not investment advice.*`;

    const { container } = render(MarkdownContent, { props: { source: sample } });

    expect(container.querySelector('h3')?.textContent?.trim()).toBe('1. Portfolio & IPS Fit');
    expect(container.querySelector('code')?.textContent).toBe('ips_demo_001');
    expect(container.querySelector('hr')).not.toBeNull();
    expect(container.querySelector('em')?.textContent).toContain('Not investment advice.');
    // Nested sub-bullet under Valuation Verdict
    expect(container.querySelectorAll('ul ul li').length).toBe(1);
    expect(screen.getByText(/DCF Intrinsic Value:/)).toBeDefined();
  });

  it('renders GFM tables with column alignment', () => {
    const md = `| Asset Class | Current (%) | In Band? |
| :--- | :---: | ---: |
| **Equity** | 67.5% | No |
| **Bonds** | 17.5% | No |`;

    const { container } = render(MarkdownContent, { props: { source: md } });

    const headers = Array.from(container.querySelectorAll('thead th'));
    expect(headers.map((h) => h.textContent?.trim())).toEqual(['Asset Class', 'Current (%)', 'In Band?']);
    expect(headers[0].className).toContain('text-left');
    expect(headers[1].className).toContain('text-center');
    expect(headers[2].className).toContain('text-right');
    expect(container.querySelectorAll('tbody tr').length).toBe(2);
  });

  it('renders allowlisted https reference links and blocks arbitrary external exfil, javascript:, and raw HTML tags', () => {
    const md = `See [SEC Filing](https://www.sec.gov) and [Exfil](https://evil.example/leak?d=secret) and [Bad](javascript:alert(1)) <script>alert("xss")</script>`;

    const { container } = render(MarkdownContent, { props: { source: md } });

    const links = container.querySelectorAll('a');
    expect(links.length).toBe(1);
    expect(links[0].getAttribute('href')).toBe('https://www.sec.gov');
    expect(container.querySelector('script')).toBeNull();
    expect(container.textContent).toContain('<script>alert("xss")</script>');
    expect(container.textContent).toContain('[Exfil](https://evil.example/leak?d=secret)');
  });

  it('parses fenced code blocks and blockquotes', () => {
    const blocks = parseMarkdown('> Advisory note\n\n```json\n{"ok":true}\n```');
    expect(blocks.map((b) => b.type)).toEqual(['blockquote', 'code']);
  });
});
