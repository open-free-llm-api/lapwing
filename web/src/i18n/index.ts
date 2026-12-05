import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import en from './locales/en.json';
import zh from './locales/zh.json';

const savedLng = localStorage.getItem('language') || 'en';
let userChangedLanguage = false;

i18n
  .use(initReactI18next)
  .init({
    resources: {
      en: { translation: en },
      zh: { translation: zh },
    },
    lng: savedLng,
    fallbackLng: 'en',
    interpolation: {
      escapeValue: false, // React already escapes values
    },
  });

// Sync html lang attribute
document.documentElement.lang = savedLng === 'zh' ? 'zh-CN' : 'en';

export const setLanguage = (lng: 'en' | 'zh', syncBackend: boolean = true) => {
  if (syncBackend) {
    userChangedLanguage = true;
  }
  localStorage.setItem('language', lng);
  document.documentElement.lang = lng === 'zh' ? 'zh-CN' : 'en';
  if (syncBackend) {
    fetch('/api/ui/settings', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ language: lng }),
    }).catch(() => {});
  }
  return i18n.changeLanguage(lng);
};

// Expose global setter for native tray language switching.
(window as any).__setLanguage = (lng: 'en' | 'zh') => {
  setLanguage(lng, false);
};

// Align initial language with backend tray setting so stale localStorage does not override it.
fetch('/api/ui/settings')
  .then((res) => res.json())
  .then((data) => {
    if (userChangedLanguage) return;
    if (data && (data.language === 'en' || data.language === 'zh')) {
      if (i18n.language !== data.language || localStorage.getItem('language') !== data.language) {
        setLanguage(data.language, false);
      }
    }
  })
  .catch(() => {});

export default i18n;
