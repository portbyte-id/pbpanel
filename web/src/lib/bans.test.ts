import { describe, expect, it } from "vitest"

import { covers, displayAddr, formatSeconds, parseSeconds } from "@/lib/bans"

describe("ban helpers", () => {
  it("writes durations in the largest exact unit and reads them back", () => {
    expect(formatSeconds(600)).toBe("10m")
    expect(formatSeconds(5400)).toBe("90m")
    expect(formatSeconds(2_592_000)).toBe("30d")
    expect(parseSeconds("90m")).toBe(5400)
    expect(parseSeconds("45")).toBe(45)
    expect(parseSeconds("soon")).toBeNull()
  })

  it("drops only the full-length mask", () => {
    expect(displayAddr("203.0.113.5/32")).toBe("203.0.113.5")
    expect(displayAddr("2001:db8::/64")).toBe("2001:db8::/64")
  })

  it("matches an address against an entry", () => {
    expect(covers("203.0.113.5/32", "203.0.113.5")).toBe(true)
    expect(covers("203.0.113.5/32", "203.0.113.6")).toBe(false)
    expect(covers("198.51.100.0/24", "198.51.100.200")).toBe(true)
    expect(covers("2001:db8:0:1::/64", "2001:db8:0:1:abcd::9")).toBe(true)
    expect(covers("2001:db8:0:1::/64", "2001:db8:0:2::9")).toBe(false)
    expect(covers("203.0.113.5/32", "not an address")).toBe(false)
  })
})
