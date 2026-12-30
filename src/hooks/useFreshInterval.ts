import { useCallback, useSyncExternalStore } from "react";

// The collector publishes one interval per source and batch. Expire it even if polling stops.
export function useFreshInterval(deadline?: number) {
  const subscribe = useCallback((notify: () => void) => {
    if (!deadline || deadline <= Date.now()) return () => {};
    const timer = window.setTimeout(notify, deadline - Date.now() + 1);
    document.addEventListener("visibilitychange", notify);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", notify);
    };
  }, [deadline]);
  return useSyncExternalStore(subscribe, () => deadline != null && Date.now() < deadline, () => false);
}
