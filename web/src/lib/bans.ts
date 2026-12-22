// Small helpers for the automatic-ban views: durations as an operator types
// them, and whether a stored ban entry covers an address.

import type { JailName } from "@/lib/api"

export const JAIL_LABELS: Record<JailName | "manual", string> = {
  sshd: "SSH logins",
  panel_login: "Panel logins",
  waf: "WAF blocks",
  http_4xx: "4xx floods",
  scanner: "Probe paths",
  abuseipdb: "AbuseIPDB",
  manual: "Manual",
}

export function jailLabel(jail: string): string {
  return (JAIL_LABELS as Record<string, string>)[jail] ?? jail
}

const UNITS: ReadonlyArray<[string, number]> = [
  ["d", 86_400],
  ["h", 3_600],
  ["m", 60],
  ["s", 1],
]

/** 5400 → "90m": the largest unit that divides the value exactly. */
export function formatSeconds(seconds: number): string {
  const unit = UNITS.find(([, size]) => seconds !== 0 && seconds % size === 0)
  return unit ? `${seconds / unit[1]}${unit[0]}` : `${seconds}s`
}

/** "90m" → 5400. A bare number is seconds. Null when it is not a duration. */
export function parseSeconds(text: string): number | null {
  const m = /^(\d+)\s*([dhms]?)$/.exec(text.trim().toLowerCase())
  if (!m) return null
  const size = UNITS.find(([u]) => u === (m[2] || "s"))![1]
  return Number(m[1]) * size
}

/** An entry without its full-length mask, as an operator reads it. */
export function displayAddr(entry: string): string {
  return entry.replace(entry.includes(":") ? /\/128$/ : /\/32$/, "")
}

function toBits(ip: string): { value: bigint; width: number } | null {
  if (!ip.includes(":")) {
    const parts = ip.split(".")
    if (parts.length !== 4 || parts.some((p) => !/^\d{1,3}$/.test(p) || Number(p) > 255)) return null
    return { value: parts.reduce((n, p) => (n << 8n) | BigInt(p), 0n), width: 32 }
  }
  const halves = ip.split("::")
  if (halves.length > 2) return null
  const groups = (half: string | undefined) => (half ? half.split(":") : [])
  const head = groups(halves[0])
  const tail = groups(halves[1])
  const gap = halves.length === 2 ? 8 - head.length - tail.length : 0
  const all = [...head, ...Array<string>(Math.max(gap, 0)).fill("0"), ...tail]
  if (all.length !== 8 || all.some((g) => !/^[0-9a-f]{1,4}$/i.test(g))) return null
  return { value: all.reduce((n, g) => (n << 16n) | BigInt(`0x${g}`), 0n), width: 128 }
}

/** Whether a ban entry ("203.0.113.5/32", "2001:db8::/64") covers an address. */
export function covers(entry: string, ip: string): boolean {
  const [base = "", mask] = entry.split("/")
  const net = toBits(base)
  const addr = toBits(ip)
  if (!net || !addr || net.width !== addr.width) return false
  const shift = BigInt(net.width - (mask === undefined ? net.width : Number(mask)))
  return net.value >> shift === addr.value >> shift
}
