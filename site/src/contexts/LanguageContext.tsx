import React, { createContext, useContext, useEffect, useState, useCallback } from "react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  clearStoredLanguage,
  persistLanguage,
  readStoredLanguage,
  resolveBrowserLanguage,
  type Language,
} from "../lib/language";

function getBrowserLanguage(): Language {
  if (typeof navigator === "undefined") return "en";
  return resolveBrowserLanguage(navigator.languages, navigator.language);
}

interface LanguageContextType {
  language: Language;
  isManuallySet: boolean;
  setLanguage: (lang: Language) => void;
  resetToDefault: () => void;
}

const LanguageContext = createContext<LanguageContextType | undefined>(undefined);

export const LanguageProvider: React.FC<{ children: ReactNode }> = ({ children }) => {
  const { i18n } = useTranslation();
  const [userLanguage, setUserLanguageState] = useState<Language | null>(readStoredLanguage);

  const setUserLanguage = useCallback((lang: Language | null) => {
    setUserLanguageState(lang);
    if (lang === null) {
      clearStoredLanguage();
    } else {
      persistLanguage(lang);
    }
  }, []);

  const language: Language = userLanguage ?? getBrowserLanguage();

  useEffect(() => {
    i18n.changeLanguage(language);
  }, [language, i18n]);

  const setLanguage = useCallback(
    (lang: Language) => {
      setUserLanguage(lang);
      i18n.changeLanguage(lang);
    },
    [i18n, setUserLanguage]
  );

  // 重置为浏览器默认语言（清除用户的手动设置）
  const resetToDefault = useCallback(() => {
    setUserLanguage(null);
    i18n.changeLanguage(getBrowserLanguage());
  }, [i18n, setUserLanguage]);

  return (
    <LanguageContext.Provider
      value={{
        language,
        isManuallySet: userLanguage !== null,
        setLanguage,
        resetToDefault,
      }}
    >
      {children}
    </LanguageContext.Provider>
  );
};

export const useLanguage = () => {
  const context = useContext(LanguageContext);
  if (context === undefined) {
    throw new Error("useLanguage must be used within a LanguageProvider");
  }
  return context;
};
