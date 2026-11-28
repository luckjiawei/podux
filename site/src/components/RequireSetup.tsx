import { Navigate, useLocation } from "react-router-dom";
import { useEffect, useState } from "react";
import { Loading } from "./Loading";
import { useSystemStore } from "../stores/systemStore";
import { isKnownInitialized, requiresInitializationCheck } from "../lib/setupSubmission";

interface RequireSetupProps {
  children: React.ReactNode;
}

/**
 * Route guard component
 * Ask the server whether the system has been initialized and redirect to the
 * setup page when it has not.
 *
 * Only an initialization completed in this tab may skip that request. The
 * persisted `settings.initialized` flag is intentionally not authoritative:
 * it survives a server-side database reset, and trusting it would strand the
 * user on the login page with no way back to /setup.
 */
export function RequireSetup({ children }: RequireSetupProps) {
  const location = useLocation();
  const { checkInitialized, settings, sessionInitialized } = useSystemStore();
  const storedInitialized = isKnownInitialized(settings);
  const mustCheck = requiresInitializationCheck({
    sessionInitialized,
    persistedInitialized: storedInitialized,
  });
  const [isInitialized, setIsInitialized] = useState<boolean | null>(
    sessionInitialized ? true : null,
  );
  const [isLoading, setIsLoading] = useState(mustCheck);

  useEffect(() => {
    // A setup completed in this session is authoritative: skip the extra
    // network round trip so a slow or stale check cannot bounce back to setup.
    if (!mustCheck) return;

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
  }, [checkInitialized, mustCheck]);

  if (!mustCheck) {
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
