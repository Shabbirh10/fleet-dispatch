"use client";

import { useCallback, useEffect, useState } from "react";
import { ApiError, api } from "@/lib/api";
import {
  clockTime,
  coordinate,
  distance,
  duration,
  money,
  orderStatusLabel,
  relativeTime,
  shortId,
} from "@/lib/format";
import { transitionsFor, type TransitionAction } from "@/lib/orderFlow";
import type { Driver, Identity, OrderDetail, OrderStatus } from "@/lib/types";
import { ErrorNote, Spinner, StatusPill } from "./ui";

interface Props {
  apiKey: string;
  orderId: string;
  drivers: Driver[];
  identity: Identity;
  version?: number;
  onClose: () => void;
  onChanged: () => void;
  onNotice: (message: string, tone?: "ok" | "error") => void;
}

export default function OrderDrawer({
  apiKey,
  orderId,
  drivers,
  identity,
  version = 0,
  onClose,
  onChanged,
  onNotice,
}: Props) {
  const [detail, setDetail] = useState<OrderDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [actionError, setActionError] = useState("");
  const [pending, setPending] = useState<OrderStatus | null>(null);
  const [confirmAction, setConfirmAction] = useState<TransitionAction | null>(null);
  const [reason, setReason] = useState("");

  const load = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const response = await api.getOrder(apiKey, orderId, signal);
        setDetail(response);
        setError("");
      } catch (caught) {
        if (caught instanceof DOMException && caught.name === "AbortError") return;
        setError(caught instanceof Error ? caught.message : "Could not load this order.");
      } finally {
        setLoading(false);
      }
    },
    [apiKey, orderId],
  );

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setDetail(null);
    setError("");
    setActionError("");
    setConfirmAction(null);
    setReason("");
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  useEffect(() => {
    if (version > 0) void load();
  }, [version, load]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const runTransition = async (action: TransitionAction) => {
    if (action.requireReason && !reason.trim()) {
      setActionError("Add a short reason before cancelling.");
      return;
    }
    setPending(action.to);
    setActionError("");
    try {
      await api.transition(apiKey, orderId, action.to, reason.trim());
      setConfirmAction(null);
      setReason("");
      await load();
      onChanged();
      onNotice(`Order ${shortId(orderId, 6)} moved to ${orderStatusLabel(action.to)}.`);
    } catch (caught) {
      if (caught instanceof ApiError) {
        setActionError(
          caught.status === 409
            ? "Someone else changed this order first. The detail has been refreshed."
            : caught.message,
        );
        if (caught.status === 409) await load();
      } else {
        setActionError("The transition could not be completed.");
      }
    } finally {
      setPending(null);
    }
  };

  const order = detail?.order;
  const actions = order ? transitionsFor(order.status) : [];
  const assignedDriver = drivers.find((driver) => driver.id === order?.assigned_driver_id);
  const canAct = identity.can_dispatch || identity.role === "driver";

  return (
    <div className="fixed inset-0 z-40 flex justify-end">
      <button
        type="button"
        aria-label="Close order detail"
        onClick={onClose}
        className="absolute inset-0 cursor-default bg-base/75 backdrop-blur-[2px]"
        tabIndex={-1}
      />
      <aside
        role="dialog"
        aria-modal="true"
        aria-label="Order detail"
        className="relative flex h-full w-full max-w-[540px] animate-slide-in flex-col border-l border-line bg-surface shadow-panel"
      >
        <div className="flex items-center justify-between gap-4 border-b border-line px-5 py-4">
          <div className="flex items-center gap-3">
            <span className="font-mono text-xs text-muted">{shortId(orderId)}</span>
            {order && <StatusPill status={order.status} />}
          </div>
          <button type="button" onClick={onClose} className="btn-ghost px-2.5 py-1.5 text-xs">
            Close
          </button>
        </div>

        <div className="flex-1 overflow-y-auto px-5 py-5">
          {loading && !detail ? (
            <div className="flex items-center gap-3 py-16 text-sm text-muted">
              <Spinner className="h-5 w-5 text-signal" /> Loading order detail
            </div>
          ) : error && !detail ? (
            <div className="space-y-4">
              <ErrorNote>{error}</ErrorNote>
              <button type="button" className="btn-ghost" onClick={() => void load()}>
                Try again
              </button>
            </div>
          ) : detail && order ? (
            <div className="space-y-6">
              <div>
                <div className="text-xs text-muted">Customer</div>
                <h2 className="mt-1 font-display text-[32px] font-semibold leading-none tracking-tight text-ink">
                  {order.customer_name}
                </h2>
                <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
                  {order.customer_phone && <span>{order.customer_phone}</span>}
                  {order.external_ref && <span className="font-mono">{order.external_ref}</span>}
                  <span suppressHydrationWarning>Created {relativeTime(order.created_at)}</span>
                </div>
              </div>

              <div className="grid grid-cols-2 gap-px border border-line bg-line sm:grid-cols-3">
                {[
                  ["ETA", order.eta_seconds > 0 ? duration(order.eta_seconds) : "—"],
                  ["Trip", distance(order.distance_meters)],
                  ["Fare", order.fare_cents > 0 ? money(order.fare_cents) : "—"],
                  ["Surge", `${order.surge_multiplier.toFixed(2)}×`],
                  ["Attempts", String(order.dispatch_attempts)],
                  ["Version", String(order.version)],
                ].map(([label, value]) => (
                  <div key={label} className="bg-surface px-3 py-3">
                    <div className="label">{label}</div>
                    <div className="mt-1 font-display text-lg font-semibold tabular-nums text-ink">{value}</div>
                  </div>
                ))}
              </div>

              <div className="space-y-3">
                <LocationRow
                  label="Pickup"
                  address={order.pickup_address}
                  coordinate={coordinate(order.pickup.lat, order.pickup.lng)}
                />
                <LocationRow
                  label="Dropoff"
                  address={order.dropoff_address}
                  coordinate={coordinate(order.dropoff.lat, order.dropoff.lng)}
                />
              </div>

              <div className="border border-line px-4 py-3">
                <div className="label">Assigned driver</div>
                {assignedDriver ? (
                  <div className="mt-1.5 flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="text-sm font-medium text-ink">{assignedDriver.name}</div>
                      <div className="text-xs text-muted">
                        {assignedDriver.vehicle_type} · pinged {relativeTime(assignedDriver.last_ping_at)}
                      </div>
                    </div>
                    <div className="text-xs text-muted">{assignedDriver.phone}</div>
                  </div>
                ) : order.assigned_driver_id ? (
                  <div className="mt-1 font-mono text-xs text-muted">{order.assigned_driver_id}</div>
                ) : (
                  <div className="mt-1 text-sm text-muted">
                    Not assigned. The dispatch engine and retry worker keep searching.
                  </div>
                )}
              </div>

              {order.cancel_reason && (
                <div className="border border-coral/40 bg-coral/10 px-4 py-3">
                  <div className="label text-coral/80">Cancellation reason</div>
                  <div className="mt-1 text-sm text-coral">{order.cancel_reason}</div>
                </div>
              )}

              <div>
                <div className="mb-3 flex items-baseline justify-between gap-3">
                  <h3 className="font-display text-lg font-semibold tracking-tight">Audit trail</h3>
                  <span className="text-[11px] text-muted">{detail.events.length} transitions</span>
                </div>
                {detail.events.length === 0 ? (
                  <p className="text-sm text-muted">No transitions recorded yet.</p>
                ) : (
                  <ol className="border-l border-line pl-4">
                    {detail.events.map((event) => {
                      const reasonText = typeof event.metadata?.reason === "string" ? event.metadata.reason : "";
                      return (
                        <li key={event.id} className="relative pb-4 last:pb-0">
                          <span className="absolute -left-[21px] top-1 h-2 w-2 rounded-full bg-signal" />
                          <div className="flex flex-wrap items-baseline justify-between gap-2">
                            <span className="text-sm text-ink">{orderStatusLabel(event.to_status)}</span>
                            <span className="font-mono text-[10px] text-muted" suppressHydrationWarning>
                              {clockTime(event.created_at)} · {relativeTime(event.created_at)}
                            </span>
                          </div>
                          <div className="mt-0.5 text-[11px] text-muted">
                            {event.from_status ? `${orderStatusLabel(event.from_status)} → ` : ""}
                            {event.actor_role}
                            {event.actor_id ? ` · ${shortId(event.actor_id, 6)}` : ""}
                          </div>
                          {reasonText && <div className="mt-1 text-xs text-coral">{reasonText}</div>}
                        </li>
                      );
                    })}
                  </ol>
                )}
              </div>

              <div className="text-[11px] text-muted">
                Route samples: {detail.route.length}.{" "}
                {detail.route.length > 0
                  ? `Latest ${relativeTime(detail.route[detail.route.length - 1]?.timestamp)}.`
                  : "Location history appears after the driver pings."}
              </div>
            </div>
          ) : null}
        </div>

        {order && (
          <div className="border-t border-line bg-surface px-5 py-4">
            {!canAct ? (
              <p className="text-xs text-muted">
                This key is read-only for order actions. Ask an admin for a dispatcher key.
              </p>
            ) : actions.length === 0 ? (
              <p className="text-xs text-muted">This order is closed. No further transitions are allowed.</p>
            ) : (
              <div className="space-y-3">
                {actionError && <ErrorNote>{actionError}</ErrorNote>}
                {confirmAction?.requireReason && (
                  <div>
                    <label className="label mb-1.5 block" htmlFor="cancel-reason">
                      Reason for cancellation
                    </label>
                    <textarea
                      id="cancel-reason"
                      value={reason}
                      onChange={(event) => setReason(event.target.value)}
                      rows={2}
                      maxLength={240}
                      className="field resize-none"
                      placeholder="Customer called to cancel"
                    />
                  </div>
                )}
                <div className="flex flex-wrap gap-2">
                  {confirmAction ? (
                    <>
                      <button
                        type="button"
                        className={confirmAction.danger ? "btn-danger" : "btn-primary"}
                        onClick={() => void runTransition(confirmAction)}
                        disabled={pending !== null}
                      >
                        {pending && <Spinner />}
                        Confirm {orderStatusLabel(confirmAction.to).toLowerCase()}
                      </button>
                      <button
                        type="button"
                        className="btn-ghost"
                        onClick={() => {
                          setConfirmAction(null);
                          setReason("");
                          setActionError("");
                        }}
                        disabled={pending !== null}
                      >
                        Back
                      </button>
                    </>
                  ) : (
                    actions.map((action) => (
                      <button
                        key={action.to}
                        type="button"
                        className={action.danger ? "btn-danger" : "btn-primary"}
                        onClick={() => {
                          setActionError("");
                          if (action.requireReason) {
                            setConfirmAction(action);
                            setReason("");
                          } else {
                            void runTransition(action);
                          }
                        }}
                        disabled={pending !== null}
                      >
                        {action.label}
                      </button>
                    ))
                  )}
                </div>
                <p className="text-[10px] text-muted">
                  Transitions are compare-and-set. A stale action returns a conflict instead of
                  overwriting another operator.
                </p>
              </div>
            )}
          </div>
        )}
      </aside>
    </div>
  );
}

function LocationRow({
  label,
  address,
  coordinate: coordinateValue,
}: {
  label: string;
  address?: string;
  coordinate: string;
}) {
  return (
    <div className="flex items-start justify-between gap-4 border border-line px-4 py-3">
      <div className="min-w-0">
        <div className="label">{label}</div>
        <div className="mt-1 truncate text-sm text-ink">{address || "No street address"}</div>
      </div>
      <div className="shrink-0 font-mono text-[10px] text-muted">{coordinateValue}</div>
    </div>
  );
}
