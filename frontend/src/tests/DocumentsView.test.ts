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

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/vue';
import DocumentsView from '../views/DocumentsView.vue';
import { apiService } from '../services/api';

describe('DocumentsView.vue', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(apiService, 'getDocuments').mockResolvedValue([
      {
        id: 'doc-1',
        filename: 'Fidelity_Stmt_Oct2023.pdf',
        size_bytes: 1258291,
        uploaded_at: '2023-10-24T09:41:00Z',
        status: 'SUCCESS',
        records_parsed: 42
      }
    ]);
  });

  it('renders ingestion dropzone, GitHub sample data links, and documents history table', async () => {
    const { container } = render(DocumentsView);
    expect(screen.getByTestId('documents-view')).toBeDefined();
    expect(screen.getByText('Documents & File Ingestion')).toBeDefined();
    expect(screen.getByTestId('upload-dropzone')).toBeDefined();
    expect(screen.getByTestId('sample-data-links')).toBeDefined();
    expect(screen.getAllByTestId('sample-fixture-link')).toHaveLength(4);
    expect(container.textContent).not.toMatch(/bigquery|firestore/i);

    await waitFor(() => {
      expect(screen.getByText('Fidelity_Stmt_Oct2023.pdf')).toBeDefined();
      expect(screen.getByText('Format')).toBeDefined();
      expect(screen.getByText('42')).toBeDefined();
    });
  });
});
