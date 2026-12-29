import { afterEach, describe, expect, it, vi } from 'vitest';
import { copyText } from './clipboard';

function setClipboard(value: unknown) {
  Object.defineProperty(navigator, 'clipboard', { value, configurable: true });
}

function setExecCommand(fn: () => boolean) {
  Object.defineProperty(document, 'execCommand', { value: fn, configurable: true });
}

describe('copyText', () => {
  afterEach(() => {
    Reflect.deleteProperty(navigator, 'clipboard');
    Reflect.deleteProperty(document, 'execCommand');
  });

  it('uses the clipboard API when available', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    setClipboard({ writeText });
    expect(await copyText('report')).toBe(true);
    expect(writeText).toHaveBeenCalledWith('report');
  });

  it('falls back over plain HTTP, where the clipboard API is missing', async () => {
    setClipboard(undefined);
    let copied = '';
    setExecCommand(() => {
      copied = document.querySelector('textarea')?.value ?? '';
      return true;
    });
    expect(await copyText('line 1\nline 2')).toBe(true);
    expect(copied).toBe('line 1\nline 2');
    expect(document.querySelector('textarea')).toBeNull();
  });

  it('reports failure when both ways are refused', async () => {
    setClipboard({ writeText: vi.fn().mockRejectedValue(new Error('denied')) });
    setExecCommand(() => false);
    expect(await copyText('report')).toBe(false);
  });
});
