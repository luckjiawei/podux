import { useState, useEffect, useMemo } from "react";
import { useNavigate } from "react-router-dom";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { useSystemStore } from "../../stores/systemStore";
import { apiPost } from "../../lib/api";
import { useLanguage } from "../../contexts/LanguageContext";
import {
  applySetupSuccess,
  createSetupSubmitter,
  type SetupInitializeInput,
} from "../../lib/setupSubmission";

async function requestInitialize(input: SetupInitializeInput): Promise<void> {
  const response = await apiPost("/api/system/initialize", {
    email: input.email,
    password: input.password,
    language: input.language,
  });

  const data = await response.json().catch(() => ({}));

  if (!response.ok) {
    throw new Error(
      typeof data.error === "string" && data.error ? data.error : "initialize_failed",
    );
  }
}

export function useSetup() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { checkInitialized, setSettings, markSessionInitialized } = useSystemStore();
  const { language, setLanguage } = useLanguage();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [checking, setChecking] = useState(true);
  const submitter = useMemo(() => createSetupSubmitter(requestInitialize), []);

  useEffect(() => {
    let cancelled = false;

    checkInitialized()
      .then((initialized) => {
        if (cancelled) return;
        if (initialized) {
          navigate("/", { replace: true });
        } else {
          setChecking(false);
        }
      })
      .catch(() => {
        if (!cancelled) setChecking(false);
      });

    return () => {
      cancelled = true;
    };
  }, [checkInitialized, navigate]);

  const handleLanguageChange = (lang: "en" | "zh") => {
    setLanguage(lang);
  };

  const validateForm = () => {
    if (!email || !password || !confirmPassword) {
      setError(t("setup.error.allFieldsRequired", "All fields are required"));
      return false;
    }

    if (password.length < 8) {
      setError(t("setup.error.passwordTooShort", "Password must be at least 8 characters"));
      return false;
    }

    if (password !== confirmPassword) {
      setError(t("setup.error.passwordMismatch", "Passwords do not match"));
      return false;
    }

    // Email validation
    const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
    if (!emailRegex.test(email)) {
      setError(t("setup.error.invalidEmail", "Invalid email address"));
      return false;
    }

    return true;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");

    if (!validateForm()) {
      return;
    }

    setLoading(true);

    const outcome = await submitter.submit({ email, password, language });

    if (outcome.status === "success") {
      toast.success(t("setup.success", "System initialized successfully! Please login."));
      applySetupSuccess({ language, setSettings, markSessionInitialized, navigate });
      return;
    }

    if (outcome.status === "ignored") {
      return;
    }

    const message =
      outcome.error instanceof Error &&
      outcome.error.message &&
      outcome.error.message !== "initialize_failed"
        ? outcome.error.message
        : t("setup.error.setupFailed", "Failed to initialize system. Please try again.");

    setError(message);
    setLoading(false);
  };

  return {
    email,
    setEmail,
    password,
    setPassword,
    confirmPassword,
    setConfirmPassword,
    language,
    handleLanguageChange,
    loading,
    error,
    handleSubmit,
    checking,
  };
}
