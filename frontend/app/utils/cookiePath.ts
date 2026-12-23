/**
 * Cookie path for subdirectory (BASE_URL) deployments.
 * The backend normalizes BASE_URL to start and end with "/".
 */
export function cookiePathFromBaseURL(baseURL: string | undefined): string {
  if (!baseURL || baseURL === '/') {
    return '/';
  }
  const withLeading = baseURL.startsWith('/') ? baseURL : `/${baseURL}`;
  return withLeading.endsWith('/') ? withLeading : `${withLeading}/`;
}
