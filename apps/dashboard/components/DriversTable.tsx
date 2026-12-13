"use client";

import { useMemo, useState } from "react";
import { coordinate, driverStatusLabel, relativeTime, shortId } from "@/lib/format";
import type { Driver, DriverStatus, Order } from "@/lib/types";
import { DriverPill, EmptyState, Spinner } from "./ui";

interface Props {
  drivers: Driver[];
  orders: Order[];
  loading?: boolean;
  onSelectOrder: (orderId: string) => void;
}

const filters: { id: "all" | DriverStatus; label: string }[] = [
  { id: "all", label: "All" },
  { id: "available", label: "Available" },
  { id: "busy", label: "On a trip" },
  { id: "offline", label: "Offline" },
];

export default function DriversTable({ drivers, orders, loading = false, onSelectOrder }: Props) {
  const [filter, setFilter] = useState<"all" | DriverStatus>("all");

  const activeOrder = (driverID: string) =>
    orders.find(
      (order) =>
        order.assigned_driver_id === driverID &&
        order.status !== "COMPLETED" &&
        order.status !== "CANCELLED",
    );

  const filtered = useMemo(
    () => drivers.filter((driver) => filter === "all" || driver.status === filter),
    [drivers, filter],
  );

  const counts = {
    available: drivers.filter((driver) => driver.status === "available").length,
    busy: drivers.filter((driver) => driver.status === "busy").length,
    offline: drivers.filter((driver) => driver.status === "offline").length,
  };

  return (
    <section className="panel">
      <div className="panel-header">
        <div className="flex items-baseline gap-3">
          <h2 className="font-display text-[22px] font-semibold leading-none tracking-tight">Drivers</h2>
          <span className="text-xs text-muted">
            {counts.available} available · {counts.busy} on trip · {counts.offline} offline
          </span>
          {loading && <Spinner className="h-3.5 w-3.5 text-signal" />}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {filters.map((candidate) => (
            <button
              key={candidate.id}
              type="button"
              onClick={() => setFilter(candidate.id)}
              className={`chip ${filter === candidate.id ? "chip-active" : ""}`}
              aria-pressed={filter === candidate.id}
            >
              {candidate.label}
            </button>
          ))}
        </div>
      </div>

      {filtered.length === 0 ? (
        <EmptyState
          title={drivers.length === 0 ? "No drivers on the roster" : "No drivers in this state"}
          detail={
            drivers.length === 0
              ? "Provision drivers with the API or the seed command, then send location pings to bring them online."
              : "Switch the filter to see the rest of the roster."
          }
        />
      ) : (
        <div className="overflow-auto">
          <table className="w-full min-w-[720px] border-collapse">
            <thead className="sticky top-0 z-10 bg-surface">
              <tr>
                <th className="table-head">Driver</th>
                <th className="table-head">Status</th>
                <th className="table-head">Vehicle</th>
                <th className="table-head">Last ping</th>
                <th className="table-head">Position</th>
                <th className="table-head">Current order</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((driver) => {
                const order = activeOrder(driver.id);
                return (
                  <tr key={driver.id} className="hover:bg-raised/70">
                    <td className="table-cell">
                      <div className="font-medium text-ink">{driver.name}</div>
                      <div className="mt-0.5 font-mono text-[10px] text-muted">{shortId(driver.id)}</div>
                    </td>
                    <td className="table-cell">
                      <DriverPill status={driver.status} />
                      <span className="sr-only">{driverStatusLabel(driver.status)}</span>
                    </td>
                    <td className="table-cell capitalize text-muted">{driver.vehicle_type}</td>
                    <td className="table-cell text-muted" suppressHydrationWarning>
                      {relativeTime(driver.last_ping_at)}
                    </td>
                    <td className="table-cell font-mono text-[11px] text-muted">
                      {coordinate(driver.last_lat, driver.last_lng)}
                    </td>
                    <td className="table-cell">
                      {order ? (
                        <button
                          type="button"
                          onClick={() => onSelectOrder(order.id)}
                          className="text-left text-sky hover:text-signal"
                        >
                          <span className="block text-xs">{order.customer_name}</span>
                          <span className="font-mono text-[10px] text-muted">{shortId(order.id)}</span>
                        </button>
                      ) : (
                        <span className="text-xs text-muted">—</span>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <div className="border-t border-line px-4 py-2.5 text-[11px] text-muted">
        A driver is evicted from the matching index after the heartbeat window expires and marked
        offline; busy drivers are never evicted mid-trip.
      </div>
    </section>
  );
}
