import { describe, expect, it } from 'vitest';

import { cookiePathFromBaseURL } from './cookiePath';

describe('cookiePathFromBaseURL', () => {
  it('defaults to /', () => {
    expect(cookiePathFromBaseURL(undefined)).toBe('/');
    expect(cookiePathFromBaseURL('/')).toBe('/');
  });

  it('keeps a normalized subdirectory path', () => {
    expect(cookiePathFromBaseURL('/capacitarr/')).toBe('/capacitarr/');
  });

  it('adds missing slashes', () => {
    expect(cookiePathFromBaseURL('capacitarr')).toBe('/capacitarr/');
    expect(cookiePathFromBaseURL('/capacitarr')).toBe('/capacitarr/');
  });
});
