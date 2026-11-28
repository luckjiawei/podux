import { Navigate, useLocation } from "react-router-dom";
import { useEffect, useState } from "react";
import { Loading } from "./Loading";
import { useSystemStore } from "../stores/systemStore";
import { isKnownInitialized } from "../lib/setupSubmission";

interface RequireSetupProps {
  children: React.ReactNode;
}

/**
 * Route guard component
 * Check if system has been initialized by checking the settings table
 * If not initialized, redirect to setup page
 */
export function RequireSetup({ children }: RequireSetupProps) {
  const location = useLocation();
  const { checkInitialized, settings } = useSystemStore();
  const storedInitialized = isKnownInitialized(settings);
  const [isInitialized, setIsInitialized] = useState<boolean | null>(
    storedInitialized ? true : null,
  );
  const [isLoading, setIsLoading] = useState(!storedInitialized);

  useEffect(() => {
    // A setup completed in this session is authoritative: skip the extra
    // network round trip so a slow or stale check cannot bounce back to setup.
    if (storedInitialized) return;

    let cancelled = false;

    checkInitialized()
      .then((initialized) => {
        if (!cancelled) setIsInitialized(initialized);
      })
      .catch(() => {
        if (!cancelled) setIsInitialized(false);
      })
      .finally(() => {
        if (!cancelled) setIsLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [checkInitialized, storedInitialized]);

  if (storedInitialized) {
    return <>{children}</>;
  }

  if (isLoading) {
    return <Loading fullscreen />;
  }

  if (!isInitialized) {
    // Not initialized, redirect to setup page
    return <Navigate to="/setup" state={{ from: location }} replace />;
  }

  return <>{children}</>;
}
