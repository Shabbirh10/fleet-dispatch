"use client";

import { useEffect, useRef, useState } from "react";
import { liveSocketURL } from "./api";
import type { LiveEvent } from "./types";

export type LiveStatus = "idle" | "connecting" | "live" | "retrying";

interface FeedState {
  events: LiveEvent[];
  status: LiveStatus;
  lastEventAt?: string;
}

const MAX_EVENTS = 120;

export function useLiveFeed(apiKey: string | null, onEvent?: (event: LiveEvent) => void) {
  const [state, setState] = useState<FeedState>({ events: [], status: apiKey ? "connecting" : "idle" });
  const eventHandler = useRef(onEvent);

  useEffect(() => {
    eventHandler.current = onEvent;
  }, [onEvent]);

  useEffect(() => {
    if (!apiKey) {
      setState({ events: [], status: "idle" });
      return;
    }

    let socket: WebSocket | null = null;
    let retryTimer: ReturnType<typeof setTimeout> | null = null;
    let closed = false;
    let attempt = 0;

    setState({ events: [], status: "connecting" });

    const connect = () => {
      if (closed) return;
      setState((current) => ({
        ...current,
        status: attempt === 0 ? "connecting" : "retrying",
      }));

      try {
        socket = new WebSocket(liveSocketURL(apiKey));
      } catch {
        scheduleRetry();
        return;
      }

      socket.onopen = () => {
        if (closed) return;
        attempt = 0;
        setState((current) => ({ ...current, status: "live" }));
      };

      socket.onmessage = (message) => {
        if (closed) return;
        let event: LiveEvent;
        try {
          event = JSON.parse(message.data as string) as LiveEvent;
        } catch {
          return;
        }
        if (event.type === "hello") {
          setState((current) => ({ ...current, status: "live" }));
          return;
        }
        setState((current) => ({
          ...current,
          status: "live",
          lastEventAt: event.ts,
          events: [event, ...current.events].slice(0, MAX_EVENTS),
        }));
        eventHandler.current?.(event);
      };

      socket.onerror = () => {
        socket?.close();
      };

      socket.onclose = () => {
        if (closed) return;
        setState((current) => ({ ...current, status: "retrying" }));
        scheduleRetry();
      };
    };

    const scheduleRetry = () => {
      if (closed) return;
      attempt += 1;
      const delay = Math.min(1000 * 2 ** Math.min(attempt, 4), 15000);
      retryTimer = setTimeout(connect, delay);
    };

    connect();

    return () => {
      closed = true;
      if (retryTimer) clearTimeout(retryTimer);
      socket?.close();
    };
  }, [apiKey]);

  return state;
}
