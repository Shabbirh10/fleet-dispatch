"use client";

import { useCallback, useEffect, useState } from "react";
import { api } from "@/lib/api";
import { compactNumber, dayLabel, money, todayUTC } from "@/lib/format";
import type { UsageSummary } from "@/lib/types";
import { ErrorNote, SectionHeading, Spinner } from "./ui";

interface Props {
  apiKey: string;
}

const metricCopy: { key: string; label: string; detail: string }[] = [
  { key: "dispatches_count", label: "Dispatches", detail: "Matching attempts billed" },
  { key: "location_pings_count", label: "Location pings", detail: "Accepted GPS samples" },
  { key: "orders_created", label: "Orders created", detail: "New dispatch requests" },
  { key: "orders_completed", label: "Orders completed", detail: "Trips closed out" },
];

export default function UsageView({ apiKey }: Props) {
  const [day, setDay] = useState(todayUTC);
  const [summary, setSummary] = useState<UsageSummary | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      try {
        const response = await api.usage(apiKey, day, signal);
        setSummary(response);
        setError("");
      } catch (caught) {
        if (caught instanceof DOMException && caught.name === "AbortError") return;
        setError(caught instanceof Error ? caught.message : "Usage could not be loaded.");
      } finally {
        setLoading(false);
      }
    },
    [apiKey, day],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  return (
    <div className="space-y-4">
      <SectionHeading
        title="Usage and billing"
        detail={
          summary
            ? `${dayLabel(summary.day)} · tenant ${summary.tenant_id.slice(0, 8)}`
            : "Daily metering for this tenant, merged from Redis counters and flushed Postgres snapshots."
        }
        action={
          <div className="flex items-end gap-2">
            <div>
              <label htmlFor="usage-day" className="label mb-1.5 block">
                UTC day
              </label>
              <input
                id="usage-day"
                type="date"
                value={day}
                max={todayUTC()}
                onChange={(event) => setDay(event.target.value || todayUTC())}
                className="field py-1.5 text-xs"
              />
            </div>
            <button type="button" className="btn-ghost py-1.5" onClick={() => void load()} disabled={loading}>
              {loading ? <Spinner /> : null}
              Refresh
            </button>
          </div>
        }
      />

      {error && <ErrorNote>{error}</ErrorNote>}

      <div className="grid gap-4 lg:grid-cols-[1.05fr_1fr]">
        <section className="panel flex flex-col justify-between">
          <div className="border-b border-line px-5 py-4">
            <div className="label">Estimated spend</div>
            <div className="mt-2 font-display text-[56px] font-semibold leading-none tabular-nums tracking-tight text-signal">
              {summary ? money(summary.estimated_cents) : loading ? "—" : money(0)}
            </div>
            <p className="mt-2 max-w-sm text-xs leading-5 text-muted">
              Sum of configured per-dispatch and per-ping rates. Base fare, distance, and time rates
              are shown for reference and are not part of this meter estimate.
            </p>
          </div>
          <div className="grid grid-cols-2">
            <div className="border-r border-line px-5 py-4">
              <div className="label">Active drivers</div>
              <div className="mt-1 font-display text-3xl font-semibold tabular-nums">
                {summary ? summary.active_drivers : "—"}
              </div>
              <div className="mt-1 text-[11px] text-muted">Fresh heartbeats in the geo index</div>
            </div>
            <div className="px-5 py-4">
              <div className="label">Metered events</div>
              <div className="mt-1 font-display text-3xl font-semibold tabular-nums">
                {summary
                  ? compactNumber(
                      metricCopy.reduce((total, metric) => total + (summary.metrics[metric.key] ?? 0), 0),
                    )
                  : "—"}
              </div>
              <div className="mt-1 text-[11px] text-muted">Across the four daily counters</div>
            </div>
          </div>
        </section>

        <section className="panel">
          <div className="panel-header">
            <h2 className="font-display text-[20px] font-semibold leading-none tracking-tight">Daily counters</h2>
            {loading && <Spinner className="h-3.5 w-3.5 text-signal" />}
          </div>
          <dl className="grid grid-cols-2">
            {metricCopy.map((metric, index) => (
              <div
                key={metric.key}
                className={`px-4 py-4 ${index % 2 === 1 ? "border-l border-line" : ""} ${
                  index >= 2 ? "border-t border-line" : ""
                }`}
              >
                <dt className="label">{metric.label}</dt>
                <dd className="mt-1 font-display text-[28px] font-semibold tabular-nums leading-none">
                  {summary ? (summary.metrics[metric.key] ?? 0).toLocaleString() : "—"}
                </dd>
                <dd className="mt-1 text-[10px] text-muted">{metric.detail}</dd>
              </div>
            ))}
          </dl>
          <div className="border-t border-line px-4 py-3 text-[11px] text-muted">
            Live Redis counters win when they exceed the last flushed snapshot, so a worker flush
            lag never under-reports usage.
          </div>
        </section>
      </div>

      <section className="panel">
        <div className="panel-header">
          <h2 className="font-display text-[20px] font-semibold leading-none tracking-tight">Plan rates</h2>
          <span className="text-[11px] text-muted">Configured with environment variables</span>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full min-w-[560px] border-collapse text-sm">
            <thead>
              <tr>
                <th className="table-head">Rate</th>
                <th className="table-head">Value</th>
                <th className="table-head">Applied by</th>
              </tr>
            </thead>
            <tbody>
              {summary ? (
                <>
                  <RateRow label="Base fare" value={money(summary.pricing.base_fare_cents)} applies="Order quote" />
                  <RateRow label="Per kilometer" value={money(summary.pricing.per_km_cents)} applies="Order quote" />
                  <RateRow label="Per minute" value={money(summary.pricing.per_min_cents)} applies="Order quote" />
                  <RateRow
                    label="Per dispatch"
                    value={money(summary.pricing.per_dispatch_cents)}
                    applies="Usage estimate"
                  />
                  <RateRow label="Per ping" value={money(summary.pricing.per_ping_cents)} applies="Usage estimate" />
                </>
              ) : (
                <tr>
                  <td className="table-cell text-muted" colSpan={3}>
                    {loading ? "Loading rates" : "No rate data"}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}

function RateRow({ label, value, applies }: { label: string; value: string; applies: string }) {
  return (
    <tr>
      <td className="table-cell text-ink">{label}</td>
      <td className="table-cell font-mono text-xs text-ink">{value}</td>
      <td className="table-cell text-xs text-muted">{applies}</td>
    </tr>
  );
}
