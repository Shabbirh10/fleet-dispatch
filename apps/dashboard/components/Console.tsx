"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import dynamic from "next/dynamic";
import AuthGate from "./AuthGate";
import DriversTable from "./DriversTable";
import LiveFeed from "./LiveFeed";
import NewOrderDialog from "./NewOrderDialog";
import OrderDrawer from "./OrderDrawer";
import OrdersTable from "./OrdersTable";
import UsageView from "./UsageView";
import { ErrorNote, Mark, SectionHeading, Spinner, Wordmark } from "./ui";
import { ApiError, api } from "@/lib/api";
import { isMoving, isWaiting, relativeTime, shortId } from "@/lib/format";
import { useLiveFeed, type LiveStatus } from "@/lib/useLiveFeed";
import type {
  CreateOrderResult,
  Driver,
  Identity,
  LiveEvent,
  Order,
  Point,
} from "@/lib/types";

const BoardMap = dynamic(() => import("./BoardMap"), {
  ssr: false,
  loading: () => <div className="h-[min(64vh,560px)] min-h-[380px] animate-pulse bg-raised" />,
});

const STORAGE_KEY = "waypoint.api_key";
const FALLBACK_CENTER: Point = { lat: 37.7749, lng: -122.4194 };

type View = "board" | "orders" | "drivers" | "usage";

interface Notice {
  text: string;
  tone: "ok" | "error";
}

export default function Console() {
  const [booted, setBooted] = useState(false);
  const [apiKey, setApiKey] = useState<string | null>(null);
  const [sessionError, setSessionError] = useState("");

  useEffect(() => {
    let cancelled = false;
    const restore = async () => {
      try {
        const stored = window.localStorage.getItem(STORAGE_KEY);
        if (stored) {
          if (!cancelled) {
            setApiKey(stored);
            setBooted(true);
          }
          return;
        }
      } catch {
        // Storage can be unavailable in hardened browsers; the key still works for this tab.
      }

      try {
        const response = await fetch("/api/demo-key", { cache: "no-store" });
        if (response.ok) {
          const { key } = (await response.json()) as { key: string };
          if (!cancelled && key) {
            window.localStorage.setItem(STORAGE_KEY, key);
            setApiKey(key);
            setBooted(true);
            return;
          }
        }
      } catch {
        // No local demo key is available; show the regular key entry screen.
      }
      if (!cancelled) setBooted(true);
    };
    void restore();
    return () => { cancelled = true; };
  }, []);

  const connect = useCallback((key: string) => {
    try {
      window.localStorage.setItem(STORAGE_KEY, key);
    } catch {
      // Ignore storage failures; keep the session in memory.
    }
    setSessionError("");
    setApiKey(key);
  }, []);

  const signOut = useCallback((message = "") => {
    try {
      window.localStorage.removeItem(STORAGE_KEY);
    } catch {
      // Ignore.
    }
    setSessionError(message);
    setApiKey(null);
  }, []);

  if (!booted) {
    return (
      <div className="flex min-h-dvh items-center justify-center gap-3 text-sm text-muted">
        <Mark className="h-8 w-8" />
        <Spinner className="text-signal" />
        Restoring workspace
      </div>
    );
  }

  if (!apiKey) {
    return <AuthGate onConnect={connect} initialError={sessionError} />;
  }

  return <Workspace key={apiKey} apiKey={apiKey} onSignOut={signOut} />;
}

function Workspace({ apiKey, onSignOut }: { apiKey: string; onSignOut: (message?: string) => void }) {
  const [identity, setIdentity] = useState<Identity | null>(null);
  const [identityLoading, setIdentityLoading] = useState(true);
  const [identityError, setIdentityError] = useState("");
  const [identityAttempt, setIdentityAttempt] = useState(0);

  const [orders, setOrders] = useState<Order[]>([]);
  const [drivers, setDrivers] = useState<Driver[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [dataError, setDataError] = useState("");
  const [lastUpdated, setLastUpdated] = useState<Date | null>(null);

  const [view, setView] = useState<View>("board");
  const [group, setGroup] = useState("all");
  const [selectedOrderId, setSelectedOrderId] = useState<string | null>(null);
  const [newOrderOpen, setNewOrderOpen] = useState(false);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [orderEventVersion, setOrderEventVersion] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setIdentityLoading(true);
    setIdentityError("");
    api
      .me(apiKey, controller.signal)
      .then((response) => {
        setIdentity(response);
        setIdentityLoading(false);
      })
      .catch((caught) => {
        if (caught instanceof DOMException && caught.name === "AbortError") return;
        if (caught instanceof ApiError && caught.status === 401) {
          onSignOut("Your API key was rejected. Connect with a current tenant key.");
          return;
        }
        setIdentityError(caught instanceof Error ? caught.message : "Could not verify this key.");
        setIdentityLoading(false);
      });
    return () => controller.abort();
  }, [apiKey, identityAttempt, onSignOut]);

  const refresh = useCallback(
    async (signal?: AbortSignal) => {
      setRefreshing(true);
      try {
        const canListDrivers = identity?.role !== "driver";
        const [orderResponse, driverResponse] = await Promise.all([
          api.listOrders(apiKey, { limit: 200 }, signal),
          canListDrivers
            ? api.listDrivers(apiKey, undefined, signal)
            : Promise.resolve({ drivers: [] as Driver[], count: 0 }),
        ]);
        setOrders(orderResponse.orders);
        setDrivers(driverResponse.drivers);
        setDataError("");
        setLastUpdated(new Date());
      } catch (caught) {
        if (caught instanceof DOMException && caught.name === "AbortError") return;
        if (caught instanceof ApiError && caught.status === 401) {
          onSignOut("Your API key is no longer valid. Connect again.");
          return;
        }
        setDataError(caught instanceof Error ? caught.message : "The board could not be refreshed.");
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [apiKey, identity, onSignOut],
  );

  useEffect(() => {
    if (!identity) return;
    const controller = new AbortController();
    void refresh(controller.signal);
    const timer = window.setInterval(() => void refresh(controller.signal), 10_000);
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
  }, [identity, refresh]);

  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(null), 6000);
    return () => window.clearTimeout(timer);
  }, [notice]);

  const refreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (refreshTimer.current) clearTimeout(refreshTimer.current);
    },
    [],
  );

  const onLiveEvent = useCallback(
    (event: LiveEvent) => {
      if (event.type === "driver.location") {
        const lat = Number(event.data?.lat);
        const lng = Number(event.data?.lng);
        if (Number.isFinite(lat) && Number.isFinite(lng)) {
          setDrivers((current) =>
            current.map((driver) =>
              driver.id === event.driver_id
                ? {
                    ...driver,
                    last_lat: lat,
                    last_lng: lng,
                    last_heading: Number(event.data?.heading) || driver.last_heading,
                    last_speed_mps: Number(event.data?.speed) || driver.last_speed_mps,
                    last_ping_at: event.ts,
                  }
                : driver,
            ),
          );
        }
        return;
      }

      if (event.order_id && event.order_id === selectedOrderId) {
        setOrderEventVersion((version) => version + 1);
      }

      if (event.type.startsWith("order.")) {
        if (refreshTimer.current) clearTimeout(refreshTimer.current);
        refreshTimer.current = setTimeout(() => void refresh(), 500);
      }
    },
    [refresh, selectedOrderId],
  );

  const live = useLiveFeed(apiKey, onLiveEvent);

  const notify = useCallback((text: string, tone: "ok" | "error" = "ok") => {
    setNotice({ text, tone });
  }, []);

  const stats = useMemo(() => {
    const today = new Date().toISOString().slice(0, 10);
    return {
      onDuty: drivers.filter((driver) => driver.status !== "offline").length,
      available: drivers.filter((driver) => driver.status === "available").length,
      busy: drivers.filter((driver) => driver.status === "busy").length,
      offline: drivers.filter((driver) => driver.status === "offline").length,
      waiting: orders.filter((order) => isWaiting(order.status)).length,
      moving: orders.filter((order) => isMoving(order.status)).length,
      completedToday: orders.filter(
        (order) =>
          order.status === "COMPLETED" &&
          (order.completed_at ?? order.updated_at).slice(0, 10) === today,
      ).length,
    };
  }, [orders, drivers]);

  const exceptions = useMemo(() => {
    const now = lastUpdated?.getTime() ?? 0;
    return orders
      .filter((order) => isWaiting(order.status))
      .map((order) => ({
        order,
        ageMinutes: Math.max(0, Math.floor((now - new Date(order.created_at).getTime()) / 60_000)),
      }))
      .sort((a, b) => b.ageMinutes - a.ageMinutes || b.order.dispatch_attempts - a.order.dispatch_attempts)
      .slice(0, 4);
  }, [orders, lastUpdated]);

  const center = useMemo<Point>(() => {
    const driver = drivers.find(
      (candidate) => candidate.last_lat !== undefined && candidate.last_lng !== undefined,
    );
    if (driver && driver.last_lat !== undefined && driver.last_lng !== undefined) {
      return { lat: driver.last_lat, lng: driver.last_lng };
    }
    if (orders.length > 0) return orders[0].pickup;
    return FALLBACK_CENTER;
  }, [drivers, orders]);

  const canDispatch = identity?.can_dispatch ?? false;
  const canSeeDrivers = identity?.role !== "driver";
  const canSeeUsage = identity?.role === "admin" || identity?.role === "viewer";

  const navItems = useMemo(() => {
    const items: { id: View; label: string; count?: number }[] = [
      { id: "board", label: "Dispatch board" },
      { id: "orders", label: "Orders", count: orders.filter((order) => isWaiting(order.status) || isMoving(order.status)).length },
    ];
    if (canSeeDrivers) {
      items.push({ id: "drivers", label: "Drivers", count: stats.onDuty });
    }
    if (canSeeUsage) {
      items.push({ id: "usage", label: "Usage and billing" });
    }
    return items;
  }, [canSeeDrivers, canSeeUsage, orders, stats.onDuty]);

  useEffect(() => {
    if (!navItems.some((item) => item.id === view)) {
      setView("board");
    }
  }, [navItems, view]);

  if (identityLoading && !identity) {
    return (
      <div className="flex min-h-dvh items-center justify-center gap-3 text-sm text-muted">
        <Mark className="h-8 w-8" />
        <Spinner className="text-signal" />
        Verifying credentials
      </div>
    );
  }

  if (!identity) {
    return (
      <div className="flex min-h-dvh items-center justify-center px-6">
        <div className="w-full max-w-md border border-line bg-surface p-6">
          <Wordmark />
          <h1 className="mt-6 font-display text-2xl tracking-tight">The workspace could not open</h1>
          <p className="mt-2 text-sm leading-6 text-muted">
            {identityError || "The API did not return an identity for this key."}
          </p>
          <div className="mt-5 flex gap-2">
            <button
              type="button"
              className="btn-primary"
              onClick={() => {
                setIdentityLoading(true);
                setIdentityAttempt((attempt) => attempt + 1);
              }}
            >
              Try again
            </button>
            <button type="button" className="btn-ghost" onClick={() => onSignOut()}>
              Use another key
            </button>
          </div>
        </div>
      </div>
    );
  }

  const title =
    view === "board"
      ? "Dispatch board"
      : view === "orders"
        ? "Orders"
        : view === "drivers"
          ? "Drivers"
          : "Usage and billing";

  const subtitle =
    view === "board"
      ? "Live positions, open work, and the tenant event stream"
      : view === "orders"
        ? "Every dispatch request and where it stands"
        : view === "drivers"
          ? "Roster, heartbeat freshness, and current assignments"
          : "Daily meters, plan rates, and estimated spend";

  return (
    <div className="min-h-dvh">
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-[240px] flex-col border-r border-line bg-surface/80 backdrop-blur-sm lg:flex">
        <div className="border-b border-line px-5 py-5">
          <Wordmark />
        </div>

        <nav className="space-y-1 p-3" aria-label="Primary">
          {navItems.map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => setView(item.id)}
              className={`nav-item ${view === item.id ? "nav-item-active" : ""}`}
              aria-current={view === item.id ? "page" : undefined}
            >
              <span>{item.label}</span>
              {item.count !== undefined && (
                <span className="font-mono text-[10px] text-muted">{item.count}</span>
              )}
            </button>
          ))}
        </nav>

        <div className="mx-3 border border-line px-3 py-3">
          <div className="label mb-2.5">Fleet state</div>
          <StateBar label="Available" value={stats.available} total={drivers.length} color="bg-mint" />
          <StateBar label="On trip" value={stats.busy} total={drivers.length} color="bg-sky" />
          <StateBar label="Offline" value={stats.offline} total={drivers.length} color="bg-muted" />
        </div>

        <div className="mt-auto border-t border-line px-4 py-4 text-[11px]">
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted">Workspace</span>
            <span className="text-ink">{identity.tenant_slug}</span>
          </div>
          <div className="mt-1 flex items-center justify-between gap-2">
            <span className="text-muted">Role</span>
            <span className="capitalize text-ink">{identity.role}</span>
          </div>
          <div className="mt-1 flex items-center justify-between gap-2">
            <span className="text-muted">Key</span>
            <span className="font-mono text-ink">
              {apiKey.slice(0, 8)}…{apiKey.slice(-4)}
            </span>
          </div>
          <button
            type="button"
            onClick={() => onSignOut()}
            className="mt-3 w-full border border-line px-2 py-1.5 text-[11px] text-muted hover:border-coral/50 hover:text-coral"
          >
            Sign out
          </button>
        </div>
      </aside>

      <div className="lg:pl-[240px]">
        <header className="sticky top-0 z-20 border-b border-line bg-base/90 backdrop-blur">
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-6">
            <div className="flex items-center gap-3">
              <div className="lg:hidden">
                <Mark className="h-8 w-8" />
              </div>
              <div>
                <h1 className="font-display text-[26px] font-semibold leading-none tracking-tight">{title}</h1>
                <p className="mt-1 hidden text-xs text-muted sm:block">{subtitle}</p>
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <ConnectionBadge status={live.status} />
              <span className="hidden text-[11px] text-muted md:inline">
                {lastUpdated ? `Updated ${relativeTime(lastUpdated.toISOString())}` : "Loading"}
              </span>
              <button
                type="button"
                className="btn-ghost px-2.5 py-1.5 text-xs"
                onClick={() => void refresh()}
                disabled={refreshing}
                aria-label="Refresh board data"
              >
                {refreshing ? <Spinner className="h-3.5 w-3.5" /> : <RefreshIcon />}
                <span className="hidden sm:inline">Refresh</span>
              </button>
              {canDispatch && (
                <button type="button" className="btn-primary px-3 py-1.5 text-xs" onClick={() => setNewOrderOpen(true)}>
                  + New dispatch
                </button>
              )}
            </div>
          </div>

          <nav className="flex gap-1 overflow-x-auto border-t border-line px-3 py-1.5 lg:hidden" aria-label="Primary">
            {navItems.map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => setView(item.id)}
                className={`whitespace-nowrap rounded-[2px] px-3 py-1.5 text-xs ${
                  view === item.id ? "bg-raised text-ink" : "text-muted hover:text-ink"
                }`}
                aria-current={view === item.id ? "page" : undefined}
              >
                {item.label}
              </button>
            ))}
          </nav>
        </header>

        <main className="px-4 pb-16 pt-4 sm:px-6">
          {notice && (
            <div
              className={`mb-4 flex items-start justify-between gap-4 border px-4 py-3 text-sm ${
                notice.tone === "error"
                  ? "border-coral/50 bg-coral/10 text-coral"
                  : "border-mint/40 bg-mint/10 text-mint"
              }`}
              role="status"
            >
              <span>{notice.text}</span>
              <button type="button" onClick={() => setNotice(null)} className="text-xs opacity-70 hover:opacity-100">
                Dismiss
              </button>
            </div>
          )}

          {dataError && (
            <div className="mb-4">
              <ErrorNote>{dataError}</ErrorNote>
            </div>
          )}

          {view === "board" && (
            <div className="space-y-4">
              <section className="panel flex divide-x divide-line overflow-x-auto" aria-label="Live totals">
                <Kpi label="On duty" value={stats.onDuty} hint={`${drivers.length} on roster`} />
                <Kpi label="Available now" value={stats.available} hint="Eligible for matching" tone="text-mint" />
                <Kpi label="Waiting" value={stats.waiting} hint="No driver confirmed" tone={stats.waiting > 0 ? "text-signal" : "text-ink"} />
                <Kpi label="Moving" value={stats.moving} hint="Assigned or in trip" tone="text-sky" />
                <Kpi label="Completed" value={stats.completedToday} hint="Loaded today" />
              </section>

              <section className="panel" aria-label="Dispatch exceptions">
                <div className="panel-header">
                  <div className="flex items-center gap-2.5">
                    <span className={`h-2 w-2 rounded-full ${exceptions.length ? "bg-signal" : "bg-mint"}`} />
                    <div>
                      <h2 className="font-display text-lg font-semibold leading-none tracking-tight">Needs attention</h2>
                      <p className="mt-1 text-[11px] text-muted">Unassigned requests, ordered by time waiting</p>
                    </div>
                    <span className="ml-1 rounded-sm border border-line px-2 py-0.5 font-mono text-xs text-ink">{stats.waiting}</span>
                  </div>
                  {stats.waiting > 0 && (
                    <button type="button" className="text-xs text-sky hover:text-ink" onClick={() => { setGroup("waiting"); setView("orders"); }}>
                      View all waiting
                    </button>
                  )}
                </div>
                {exceptions.length === 0 ? (
                  <div className="flex items-center gap-3 px-4 py-4 text-sm text-muted">
                    <span className="flex h-7 w-7 items-center justify-center rounded-full border border-mint/30 bg-mint/10 text-mint">✓</span>
                    All requests have a driver or are complete.
                  </div>
                ) : (
                  <div className="divide-y divide-line-soft">
                    {exceptions.map(({ order, ageMinutes }) => (
                      <button key={order.id} type="button" onClick={() => setSelectedOrderId(order.id)} className="flex w-full flex-wrap items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-raised/70">
                        <span className="min-w-[180px] flex-1">
                          <span className="block text-sm font-medium text-ink">{order.customer_name}</span>
                          <span className="mt-0.5 block truncate text-xs text-muted">{order.pickup_address || `Pickup ${order.pickup.lat.toFixed(4)}, ${order.pickup.lng.toFixed(4)}`}</span>
                        </span>
                        <span className="flex items-center gap-4 text-xs">
                          <span className="text-muted">{order.dispatch_attempts > 1 ? `${order.dispatch_attempts} match attempts` : "No driver assigned"}</span>
                          <span className={`min-w-[70px] text-right font-medium tabular-nums ${ageMinutes >= 5 ? "text-coral" : "text-signal"}`}>{ageMinutes < 1 ? "Just now" : `${ageMinutes}m waiting`}</span>
                          <span aria-hidden="true" className="text-muted">›</span>
                        </span>
                      </button>
                    ))}
                  </div>
                )}
              </section>

              <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_350px]">
                <section className="panel overflow-hidden">
                  <div className="panel-header">
                    <div>
                      <h2 className="font-display text-[22px] font-semibold leading-none tracking-tight">Operations map</h2>
                      <p className="mt-1 text-[11px] text-muted">
                        Active orders and fresh driver fixes, auto-fitted to the tenant
                      </p>
                    </div>
                    <span className={`chip ${stats.waiting > 0 ? "chip-active" : ""}`}>
                      {stats.waiting} waiting
                    </span>
                  </div>
                  <BoardMap
                    drivers={drivers}
                    orders={orders}
                    selectedOrderId={selectedOrderId ?? undefined}
                    onSelectOrder={setSelectedOrderId}
                  />
                </section>

                <LiveFeed
                  events={live.events}
                  status={live.status}
                  drivers={drivers}
                  orders={orders}
                  onSelectOrder={setSelectedOrderId}
                />
              </div>

              <OrdersTable
                orders={orders}
                drivers={drivers}
                group={group}
                onGroupChange={setGroup}
                onSelect={setSelectedOrderId}
                selectedId={selectedOrderId ?? undefined}
                loading={refreshing}
                constrained
              />
            </div>
          )}

          {view === "orders" && (
            <div className="space-y-4">
              <SectionHeading
                title="All orders"
                detail="Filter the ledger, then open an order to inspect its audit trail and advance it."
                action={
                  canDispatch ? (
                    <button type="button" className="btn-primary" onClick={() => setNewOrderOpen(true)}>
                      + New dispatch
                    </button>
                  ) : null
                }
              />
              <OrdersTable
                orders={orders}
                drivers={drivers}
                group={group}
                onGroupChange={setGroup}
                onSelect={setSelectedOrderId}
                selectedId={selectedOrderId ?? undefined}
                loading={refreshing}
                showSearch
              />
            </div>
          )}

          {view === "drivers" && (
            <div className="space-y-4">
              <SectionHeading
                title="Driver roster"
                detail="Heartbeat age decides eligibility. Busy drivers stay indexed until their trip closes."
              />
              <DriversTable
                drivers={drivers}
                orders={orders}
                loading={refreshing}
                onSelectOrder={setSelectedOrderId}
              />
            </div>
          )}

          {view === "usage" && <UsageView apiKey={apiKey} />}

          {loading && !orders.length && !drivers.length && (
            <div className="mt-6 flex items-center gap-2 text-xs text-muted">
              <Spinner className="text-signal" /> Loading tenant data
            </div>
          )}
        </main>
      </div>

      {selectedOrderId && (
        <OrderDrawer
          apiKey={apiKey}
          orderId={selectedOrderId}
          drivers={drivers}
          identity={identity}
          version={orderEventVersion}
          onClose={() => setSelectedOrderId(null)}
          onChanged={() => void refresh()}
          onNotice={notify}
        />
      )}

      {newOrderOpen && (
        <NewOrderDialog
          apiKey={apiKey}
          center={center}
          onClose={() => setNewOrderOpen(false)}
          onCreated={(result: CreateOrderResult) => {
            setNewOrderOpen(false);
            setSelectedOrderId(result.order.id);
            notify(
              result.matched
                ? `Order ${shortId(result.order.id, 6)} assigned within the pickup radius.`
                : `Order ${shortId(result.order.id, 6)} is searching; the worker will retry.`,
            );
            void refresh();
          }}
        />
      )}
    </div>
  );
}

function Kpi({
  label,
  value,
  hint,
  tone = "text-ink",
}: {
  label: string;
  value: number;
  hint: string;
  tone?: string;
}) {
  return (
    <div className="min-w-[145px] flex-1 px-4 py-3.5">
      <div className="label">{label}</div>
      <div className={`mt-1.5 font-display text-[34px] font-semibold leading-none tabular-nums tracking-tight ${tone}`}>
        {value}
      </div>
      <div className="mt-1 text-[11px] text-muted">{hint}</div>
    </div>
  );
}

function StateBar({
  label,
  value,
  total,
  color,
}: {
  label: string;
  value: number;
  total: number;
  color: string;
}) {
  const percent = total > 0 ? Math.round((value / total) * 100) : 0;
  return (
    <div className="mb-2 last:mb-0">
      <div className="flex items-baseline justify-between gap-2 text-[11px]">
        <span className="text-muted">{label}</span>
        <span className="font-mono text-ink">{value}</span>
      </div>
      <div className="mt-1 h-1 bg-line-soft">
        <div className={`h-1 ${color}`} style={{ width: `${percent}%` }} />
      </div>
    </div>
  );
}

function ConnectionBadge({ status }: { status: LiveStatus }) {
  const copy =
    status === "live"
      ? "Live"
      : status === "connecting"
        ? "Connecting"
        : status === "retrying"
          ? "Reconnecting"
          : "Offline";
  const color =
    status === "live"
      ? "bg-mint"
      : status === "retrying"
        ? "bg-coral"
        : status === "connecting"
          ? "bg-signal"
          : "bg-muted";
  return (
    <span className="inline-flex items-center gap-1.5 border border-line px-2 py-1 text-[11px] text-muted">
      <span className={`h-1.5 w-1.5 rounded-full ${color} ${status === "live" ? "" : "animate-blink"}`} />
      {copy}
    </span>
  );
}

function RefreshIcon() {
  return (
    <svg viewBox="0 0 20 20" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true">
      <path d="M16 6.5A7 7 0 1 0 17 12" />
      <path d="M16 2v4.5h-4.5" />
    </svg>
  );
}
