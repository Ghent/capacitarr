import { cookiePathFromBaseURL } from '~/utils/cookiePath';

/**
 * Locale cookie scoped to Nuxt app.baseURL / runtime BASE_URL.
 *
 * @nuxtjs/i18n writes capacitarr-locale with path "/". That would share the
 * locale across every app on the host. Capacitarr stores the same cookie at
 * the normalized BASE_URL path instead.
 */
export function useLocaleCookie() {
  const config = useRuntimeConfig();
  return useCookie<string | null>('capacitarr-locale', {
    path: cookiePathFromBaseURL(config.app.baseURL),
    sameSite: 'lax',
    maxAge: 60 * 60 * 24 * 365,
  });
}
