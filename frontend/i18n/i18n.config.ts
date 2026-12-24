// Vue I18n options. The fallbackLocale in nuxt.config.ts only affects browser
// language detection. This one shows English text when a translation is missing.
export default defineI18nConfig(() => ({
  fallbackLocale: 'en',
}));
