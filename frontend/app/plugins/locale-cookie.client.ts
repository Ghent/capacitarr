import { cookiePathFromBaseURL } from '~/utils/cookiePath';

/**
 * Restore and persist the UI locale in a BASE_URL-scoped cookie.
 * i18n cookie detection is disabled in nuxt.config.ts because that module
 * hardcodes cookie path "/".
 *
 * Use nuxtApp.$i18n here. useI18n() is a component composable and throws
 * when called from this plugin.
 */
export default defineNuxtPlugin({
  name: 'capacitarr-locale-cookie',
  dependsOn: ['i18n:plugin'],
  async setup(nuxtApp) {
    const localeCookie = useLocaleCookie();
    const i18n = nuxtApp.$i18n;
    const cookiePath = cookiePathFromBaseURL(useRuntimeConfig().app.baseURL);
    const savedLocale = localeCookie.value;
    const matchedLocale = i18n.locales.value
      .map((entry) => (typeof entry === 'string' ? entry : entry.code))
      .find((code) => code === savedLocale);

    if (matchedLocale) {
      if (matchedLocale !== i18n.locale.value) {
        await i18n.setLocale(matchedLocale);
      }
    } else if (i18n.locale.value) {
      localeCookie.value = i18n.locale.value;
    }

    if (cookiePath !== '/' && import.meta.client) {
      // Drop a legacy locale cookie that i18n previously wrote at path "/".
      document.cookie = 'capacitarr-locale=; Max-Age=0; path=/';
      if (i18n.locale.value) {
        localeCookie.value = i18n.locale.value;
      }
    }

    watch(i18n.locale, (value) => {
      localeCookie.value = value;
    });
  },
});
