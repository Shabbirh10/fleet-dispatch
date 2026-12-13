import { readFile } from "node:fs/promises";
import { NextRequest, NextResponse } from "next/server";

export const dynamic = "force-dynamic";

export async function GET(request: NextRequest) {
  const host = request.headers.get("host")?.split(":")[0]?.toLowerCase();
  if (host !== "localhost" && host !== "127.0.0.1" && host !== "::1") {
    return NextResponse.json({ error: "Not found" }, { status: 404 });
  }

  try {
    const key = (await readFile("/app/.demo/admin-key", "utf8")).trim();
    if (!key) return NextResponse.json({ error: "Not found" }, { status: 404 });
    return NextResponse.json({ key }, { headers: { "Cache-Control": "no-store" } });
  } catch {
    return NextResponse.json({ error: "Not found" }, { status: 404 });
  }
}
