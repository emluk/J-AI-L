import { useEffect, useRef } from "react";
import { events } from "../api/backend";

/** Subscribes to a backend event for the lifetime of the component. */
export function useBackendEvent<T = any>(name: string, handler: (data: T) => void) {
  const ref = useRef(handler);
  ref.current = handler;
  useEffect(() => events.on(name, (d: T) => ref.current(d)), [name]);
}
