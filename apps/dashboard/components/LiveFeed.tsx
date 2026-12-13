"use client";

import { useEffect, useState } from "react";
import type { LiveStatus } from "@/lib/useLiveFeed";
import { clockTime, eventLabel, orderStatusLabel, relativeTime, shortId } from "@/lib/format";
import type { Driver, LiveEvent, Order, OrderStatus } from "@/lib/types";
import { EmptyState } from "./ui";

interface Props {
  events: LiveEvent[];
  status: LiveStatus;
  drivers: Driver[];
  orders: Order[];
  onSelectOrder: (orderId: string) => void;
}

const statusCopy: Record<LiveStatus, string> = {
  idle: "Offline",
  connecting: "Connecting",
  live: "Live",
  retrying: "Reconnecting",
};

const statusColor: Record<LiveStatus, string> = {
  idle: "bg-muted",
  connecting: "bg-signal animate-blink",
  live: "bg-mint",
  retrying: "bg-coral animate-blink",
};

export default function LiveFeed({ events, status, drivers, orders, onSelectOrder }: Props) {
  const [now, setNow] = useState(() => Date.now());
  const [paused, setPaused] = useState(false);

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 15_000);
    return () => window.clearInterval(timer);
  }, []);

  const driverName = (id?: string) => drivers.find((driver) => driver.id === id)?.name;
  const orderFor = (id?: string) => orders.find((order) => order.id === id);
  const visibleEvents = events.slice(0, 40);

  return (
    <aside className="panel flex min-h-[380px] flex-col">
      <div className="panel-header">
        <div>
          <div className="flex items-center gap-2">
            <span className={`h-2 w-2 rounded-full ${statusColor[status]}`} />
            <h2 className="font-display text-[20px] font-semibold leading-none tracking-tight">Live feed</h2>
          </div>
          <div className="mt-1 text-[11px] text-muted">
            {statusCopy[status]} · {events.length} event{events.length === 1 ? "" : "s"} this session
          </div>
        </div>
        <button
          type="button"
          onClick={() => setPaused((value) => !value)}
          className={`chip ${paused ? "chip-active" : ""}`}
          aria-pressed={paused}
        >
          {paused ? "Paused" : "Pause"}
        </button>
      </div>

      <div className="max-h-[440px] flex-1 overflow-y-auto">
        {visibleEvents.length === 0 ? (
          <EmptyState
            title="Listening for the first event"
            detail="Driver pings, assignments, and trip updates arrive here over the tenant's WebSocket channel."
          />
        ) : (
          <ol className="divide-y divide-line-soft">
            {visibleEvents.map((event, index) => {
              const order = orderFor(event.order_id);
              const statusValue = event.data?.status as OrderStatus | undefined;
              const assigned = event.data?.assigned_driver_id as string | undefined;
              const eventDriver = event.driver_id || (event.data?.driver_id as string | undefined) || assigned;
              const name = driverName(eventDriver);
              const color =
                event.type === "driver.location"
                  ? "bg-mint"
                  : event.type === "driver.offline"
                    ? "bg-coral"
                    : event.type === "order.assigned"
                      ? "bg-sky"
                      : "bg-signal";
              return (
                <li key={`${event.ts}-${event.type}-${index}`}>
                  <button
                    type="button"
                    onClick={() => event.order_id && onSelectOrder(event.order_id)}
                    className={`flex w-full items-start gap-3 px-4 py-2.5 text-left transition-colors ${
                      event.order_id ? "hover:bg-raised/70" : "cursor-default"
                    } ${paused && index === 0 ? "opacity-60" : ""}`}
                  >
                    <span className={`mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full ${color}`} />
                    <span className="min-w-0 flex-1">
                      <span className="flex items-baseline justify-between gap-3">
                        <span className="truncate text-xs font-medium text-ink">
                          {eventLabel(event.type)}
                          {statusValue ? ` · ${orderStatusLabel(statusValue)}` : ""}
                        </span>
                        <span
                          className="shrink-0 font-mono text-[10px] text-muted"
                          title={clockTime(event.ts)}
                          suppressHydrationWarning
                        >
                          {now ? relativeTime(event.ts, now) : ""}
                        </span>
                      </span>
                      <span className="mt-0.5 block truncate text-[11px] text-muted">
                        {order ? order.customer_name : event.order_id ? `Order ${shortId(event.order_id)}` : ""}
                        {order && event.order_id ? ` · ${shortId(event.order_id, 6)}` : ""}
                        {name ? ` · ${name}` : eventDriver && !order ? ` · Driver ${shortId(eventDriver, 6)}` : ""}
                        {event.type === "driver.location" && event.data?.lat !== undefined
                          ? ` · ${Number(event.data.lat).toFixed(3)}, ${Number(event.data.lng).toFixed(3)}`
                          : ""}
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ol>
        )}
      </div>

      <div className="border-t border-line px-4 py-2.5 text-[11px] text-muted">
        {status === "live"
          ? "Streaming from the tenant channel. Slow consumers are disconnected, not buffered forever."
          : status === "retrying"
            ? "Connection dropped. Retrying with backoff; polling continues."
            : "Establishing the live channel."}
      </div>
    </aside>
  );
}
