"use client";

import { useState } from "react";
import {
  duration,
  money,
  relativeTime,
  shortId,
} from "@/lib/format";
import { matchesGroup, statusGroups } from "@/lib/orderFlow";
import type { Driver, Order } from "@/lib/types";
import { EmptyState, Spinner, StatusPill } from "./ui";

interface Props {
  orders: Order[];
  drivers: Driver[];
  group: string;
  onGroupChange: (group: string) => void;
  onSelect: (orderId: string) => void;
  selectedId?: string;
  loading?: boolean;
  showSearch?: boolean;
  constrained?: boolean;
  title?: string;
}

export default function OrdersTable({
  orders,
  drivers,
  group,
  onGroupChange,
  onSelect,
  selectedId,
  loading = false,
  showSearch = false,
  constrained = false,
  title = "Orders",
}: Props) {
  const [query, setQuery] = useState("");

  const driverName = (id?: string) => {
    if (!id) return "Unassigned";
    const driver = drivers.find((candidate) => candidate.id === id);
    return driver ? driver.name : shortId(id, 6);
  };

  const needle = query.trim().toLowerCase();
  const filtered = orders.filter((order) => {
    if (!matchesGroup(order.status, group)) return false;
    if (!needle) return true;
    return (
      order.customer_name.toLowerCase().includes(needle) ||
      order.id.toLowerCase().includes(needle) ||
      (order.external_ref ?? "").toLowerCase().includes(needle) ||
      (order.pickup_address ?? "").toLowerCase().includes(needle) ||
      driverName(order.assigned_driver_id).toLowerCase().includes(needle)
    );
  });

  return (
    <section className="panel">
      <div className="panel-header">
        <div className="flex items-baseline gap-3">
          <h2 className="font-display text-[22px] font-semibold leading-none tracking-tight">{title}</h2>
          <span className="text-xs text-muted">
            {filtered.length} of {orders.length}
          </span>
          {loading && <Spinner className="h-3.5 w-3.5 text-signal" />}
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {statusGroups.map((candidate) => (
            <button
              key={candidate.id}
              type="button"
              onClick={() => onGroupChange(candidate.id)}
              className={`chip ${group === candidate.id ? "chip-active" : ""}`}
              aria-pressed={group === candidate.id}
            >
              {candidate.label}
            </button>
          ))}
        </div>
      </div>

      {showSearch && (
        <div className="border-b border-line px-4 py-2.5">
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="Search customer, order id, address, or driver"
            className="field max-w-md py-1.5 text-xs"
            aria-label="Search orders"
          />
        </div>
      )}

      {filtered.length === 0 ? (
        <EmptyState
          title={orders.length === 0 ? "No orders yet" : "No orders in this view"}
          detail={
            orders.length === 0
              ? "Create an order and the dispatch engine will look for the nearest available driver."
              : "Change the status group or clear the search to see more orders."
          }
        />
      ) : (
        <div className={`overflow-auto ${constrained ? "max-h-[440px]" : ""}`}>
          <table className="w-full min-w-[720px] border-collapse">
            <thead className="sticky top-0 z-10 bg-surface">
              <tr>
                <th className="table-head">Customer</th>
                <th className="table-head">Status</th>
                <th className="table-head">Driver</th>
                <th className="table-head text-right">ETA</th>
                <th className="table-head text-right">Fare</th>
                <th className="table-head text-right">Surge</th>
                <th className="table-head text-right">Created</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((order) => (
                <tr
                  key={order.id}
                  tabIndex={0}
                  role="button"
                  aria-label={`Open order for ${order.customer_name}`}
                  aria-pressed={selectedId === order.id}
                  onClick={() => onSelect(order.id)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter" || event.key === " ") {
                      event.preventDefault();
                      onSelect(order.id);
                    }
                  }}
                  className={`cursor-pointer transition-colors hover:bg-raised/70 ${
                    selectedId === order.id ? "bg-raised/90" : ""
                  }`}
                >
                  <td className="table-cell">
                    <div className="font-medium text-ink">{order.customer_name}</div>
                    <div className="mt-0.5 flex items-center gap-2 font-mono text-[10px] text-muted">
                      <span>{shortId(order.id)}</span>
                      {order.pickup_address && <span className="truncate">{order.pickup_address}</span>}
                    </div>
                  </td>
                  <td className="table-cell">
                    <StatusPill status={order.status} />
                  </td>
                  <td className="table-cell text-muted">{driverName(order.assigned_driver_id)}</td>
                  <td className="table-cell text-right tabular-nums text-muted">
                    {order.eta_seconds > 0 ? duration(order.eta_seconds) : "—"}
                  </td>
                  <td className="table-cell text-right tabular-nums text-ink">
                    {order.fare_cents > 0 ? money(order.fare_cents) : "—"}
                  </td>
                  <td className="table-cell text-right tabular-nums">
                    <span className={order.surge_multiplier > 1.01 ? "text-signal" : "text-muted"}>
                      {order.surge_multiplier > 0 ? `${order.surge_multiplier.toFixed(2)}×` : "—"}
                    </span>
                  </td>
                  <td className="table-cell text-right text-xs text-muted">
                    <span suppressHydrationWarning>{relativeTime(order.created_at)}</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
