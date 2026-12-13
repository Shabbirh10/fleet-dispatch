"use client";

import { useState } from "react";
import Link from "next/link";
import { API_BASE, ApiError, api } from "@/lib/api";
import { ErrorNote, Mark, Spinner } from "./ui";

interface Props {
  onConnect: (apiKey: string) => void;
  initialError?: string;
}

export default function AuthGate({ onConnect, initialError }: Props) {
  const [key, setKey] = useState("");
  const [error, setError] = useState(initialError ?? "");
  const [checking, setChecking] = useState(false);
  const [reveal, setReveal] = useState(false);

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    const trimmed = key.trim();
    if (!trimmed) {
      setError("Enter an API key to open the board.");
      return;
    }
    setChecking(true);
    setError("");
    try {
      await api.me(trimmed);
      onConnect(trimmed);
    } catch (caught) {
      if (caught instanceof ApiError) {
        setError(
          caught.status === 401
            ? "That key was not accepted. Check that it is current and belongs to an active tenant."
            : caught.message,
        );
      } else {
        setError("Could not verify the key. Try again.");
      }
    } finally {
      setChecking(false);
    }
  };

  return (
    <main className="grid min-h-dvh min-[900px]:grid-cols-[minmax(0,1.15fr)_minmax(380px,0.85fr)]">
      <section className="relative flex flex-col justify-between overflow-hidden border-b border-line px-6 py-8 sm:px-10 min-[900px]:border-b-0 min-[900px]:border-r min-[900px]:px-10 min-[900px]:py-10">
        <div className="flex items-center gap-3">
          <Mark className="h-10 w-10" />
          <div>
            <div className="font-display text-2xl font-semibold leading-none tracking-tight">Waypoint</div>
            <div className="mt-1 text-xs text-muted">Real-time fleet operations</div>
          </div>
        </div>

        <div className="relative z-10 max-w-2xl py-14">
          <h1 className="font-display text-[clamp(3rem,6.4vw,5.4rem)] font-semibold leading-[0.92] tracking-tightest text-ink">
            Dispatch from
            <br />
            the map, not
            <br />
            <span className="text-signal">the spreadsheet.</span>
          </h1>
          <p className="mt-7 max-w-lg text-[15px] leading-6 text-muted">
            Driver pings, nearest-vehicle matching, and every order transition in one auditable board.
            Built for operators who need the current picture, not a cached one.
          </p>

          <dl className="mt-10 grid max-w-xl grid-cols-1 border border-line sm:grid-cols-3">
            {[
              ["Tenant scoped", "Keys, geo indexes, and orders never cross tenants."],
              ["Live transport", "WebSocket events fan out through Redis Pub/Sub."],
              ["Role aware", "Cancellation and trip actions follow RBAC."],
            ].map(([term, description], index) => (
              <div
                key={term}
                className={`px-4 py-4 ${index > 0 ? "border-t border-line sm:border-l sm:border-t-0" : ""}`}
              >
                <dt className="text-sm font-medium text-ink">{term}</dt>
                <dd className="mt-1 text-xs leading-5 text-muted">{description}</dd>
              </div>
            ))}
          </dl>
        </div>

        <div className="relative z-10 flex items-center justify-between gap-4 text-[11px] text-muted">
          <span>API {API_BASE}</span>
          <span>PostGIS + Redis Geo</span>
        </div>

        <RoutePlot />
      </section>

      <section className="flex items-center justify-center px-5 py-10 sm:px-10 min-[900px]:px-7">
        <div className="w-full max-w-md">
          <div className="mb-8">
            <div className="text-sm text-muted">Ready for a quick tour?</div>
            <h2 className="mt-2 font-display text-[34px] font-semibold leading-none tracking-tight">
              Open the live demo
            </h2>
            <p className="mt-3 text-sm leading-6 text-muted">
              Connect with a demo workspace key to explore live dispatch, the driver map, order
              history, and usage. Your key stays in this browser and goes directly to the API.
            </p>
          </div>

          <form onSubmit={submit} className="space-y-4">
            <div>
              <label htmlFor="api-key" className="label mb-1.5 block">
                Demo workspace key
              </label>
              <div className="relative">
                <input
                  id="api-key"
                  type={reveal ? "text" : "password"}
                  value={key}
                  onChange={(event) => setKey(event.target.value)}
                  placeholder="fdk_..."
                  autoComplete="off"
                  spellCheck={false}
                  className="field pr-16 font-mono text-[13px]"
                />
                <button
                  type="button"
                  onClick={() => setReveal((value) => !value)}
                  className="absolute inset-y-0 right-0 px-3 text-[11px] text-muted hover:text-ink"
                >
                  {reveal ? "Hide" : "Show"}
                </button>
              </div>
              <p className="mt-2 text-xs leading-5 text-muted">
                Start the stack, then run{" "}
                <code className="border border-line bg-raised px-1 py-0.5 text-[11px] text-ink">make demo</code>{" "}
                in the project folder. Paste the Admin key it prints here.
              </p>
            </div>

            {error && <ErrorNote>{error}</ErrorNote>}

            <button type="submit" disabled={checking} className="btn-primary w-full py-2.5">
              {checking && <Spinner />}
              {checking ? "Checking key" : "Open dispatch board"}
            </button>
          </form>

          <div className="mt-8 border-t border-line pt-5">
            <Link href="/demo" className="btn-ghost mb-5 w-full">Explore the read-only sample first →</Link>
            <div className="label mb-3">A useful five minute tour</div>
            <ol className="space-y-3 text-xs text-muted">
              <li className="flex gap-3"><span className="flex h-5 w-5 shrink-0 items-center justify-center border border-line text-signal">1</span><span><strong className="font-medium text-ink">Watch dispatch happen.</strong> Create an order and see the nearest available driver get assigned.</span></li>
              <li className="flex gap-3"><span className="flex h-5 w-5 shrink-0 items-center justify-center border border-line text-signal">2</span><span><strong className="font-medium text-ink">Follow the trip.</strong> Open its audit trail and advance it through pickup to completion.</span></li>
              <li className="flex gap-3"><span className="flex h-5 w-5 shrink-0 items-center justify-center border border-line text-signal">3</span><span><strong className="font-medium text-ink">Explore the system.</strong> Review live driver positions, tenant isolation, and usage.</span></li>
            </ol>
          </div>
        </div>
      </section>
    </main>
  );
}

function RoutePlot() {
  return (
    <svg
      viewBox="0 0 900 460"
      aria-hidden="true"
      className="pointer-events-none absolute -bottom-16 -right-24 w-[680px] max-w-[78%] opacity-[0.28]"
    >
      <defs>
        <pattern id="auth-grid" width="46" height="46" patternUnits="userSpaceOnUse">
          <path d="M46 0H0V46" fill="none" stroke="#2A556C" strokeWidth="0.7" />
        </pattern>
      </defs>
      <rect width="900" height="460" fill="url(#auth-grid)" />
      <path
        d="M90 330C180 300 205 210 300 224C390 238 410 344 512 320C600 300 634 186 726 174C780 168 812 196 840 232"
        fill="none"
        stroke="#F5A623"
        strokeWidth="2"
        strokeDasharray="9 8"
      />
      {[
        [90, 330],
        [300, 224],
        [512, 320],
        [726, 174],
        [840, 232],
      ].map(([x, y], index) => (
        <g key={`${x}-${y}`}>
          <rect x={x - 7} y={y - 7} width="14" height="14" transform={`rotate(45 ${x} ${y})`} fill={index === 1 ? "#F5A623" : "#55D6A9"} />
        </g>
      ))}
      <circle cx="512" cy="320" r="26" fill="none" stroke="#6FB6E0" strokeWidth="1.2" strokeDasharray="3 5" />
    </svg>
  );
}
