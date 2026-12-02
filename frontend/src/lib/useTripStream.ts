import { useEffect, useRef } from "react";
import type { QueueStatus, Trip } from "./types";

interface Handlers {
  onQueue?: (queue: QueueStatus) => void;
  onTrip?: (trip: Trip) => void;
}

/**
 * Subscribes to the trip's SSE stream. The access token is passed as a query
 * parameter because EventSource cannot set an Authorization header; the API accepts
 * the token from the query only for this endpoint.
 */
export function useTripStream(tripId: string | undefined, token: string | null, handlers: Handlers) {
  const ref = useRef(handlers);
  ref.current = handlers;

  useEffect(() => {
    if (!tripId || !token) return;
    let closed = false;
    let source: EventSource | null = null;
    let retry = 0;
    let timer = 0;

    const connect = () => {
      if (closed) return;
      const url = `/api/v1/trips/${encodeURIComponent(tripId)}/stream?access_token=${encodeURIComponent(token)}`;
      source = new EventSource(url);
      source.onopen = () => {
        retry = 0;
      };
      source.addEventListener("queue", (event) => {
        try {
          ref.current.onQueue?.(JSON.parse((event as MessageEvent).data) as QueueStatus);
        } catch {
          /* ignore malformed frame */
        }
      });
      source.addEventListener("trip", (event) => {
        try {
          ref.current.onTrip?.(JSON.parse((event as MessageEvent).data) as Trip);
        } catch {
          /* ignore malformed frame */
        }
      });
      source.onerror = () => {
        source?.close();
        source = null;
        if (closed) return;
        retry = Math.min(retry + 1, 5);
        timer = window.setTimeout(connect, Math.min(1000 * 2 ** retry, 15000));
      };
    };

    connect();
    return () => {
      closed = true;
      window.clearTimeout(timer);
      source?.close();
    };
  }, [tripId, token]);
}
