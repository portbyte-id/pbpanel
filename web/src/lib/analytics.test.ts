import { describe, expect, it } from "vitest"

import { analyticsQuery, botSharePercent, changeFraction, rangeDays, visitorsText } from "@/lib/analytics"

describe("rangeDays", () => {
  it("covers the last N days ending today, both ends inclusive", () => {
    const now = new Date(2026, 11, 12)
    expect(rangeDays(1, now)).toEqual({ from: "2026-12-12", to: "2026-12-12" })
    expect(rangeDays(30, now)).toEqual({ from: "2026-11-13", to: "2026-12-12" })
  })
})

describe("analyticsQuery", () => {
  it("drops empty and false values and writes true as 1", () => {
    expect(analyticsQuery({ from: "2026-01-01", to: "2026-01-31", bots: false, step: "" })).toBe("?from=2026-01-01&to=2026-01-31")
    expect(analyticsQuery({ bots: true })).toBe("?bots=1")
    expect(analyticsQuery({})).toBe("")
  })
})

describe("botSharePercent", () => {
  it("shows zero for no bots and one decimal otherwise", () => {
    expect(botSharePercent(0)).toBe("0%")
    expect(botSharePercent(Number.NaN)).toBe("0%")
    expect(botSharePercent(0.125)).toBe("12.5%")
  })
})

describe("visitorsText", () => {
  it("marks rows without a visitor estimate", () => {
    expect(visitorsText(12.4, false)).toBe("—")
    expect(visitorsText(12.4, true)).toBe("about 12")
  })
})

describe("changeFraction", () => {
  it("is undefined when there is no previous period to compare", () => {
    expect(changeFraction(10, 0)).toBeUndefined()
  })
  it("is the relative change against the previous period", () => {
    expect(changeFraction(150, 100)).toBeCloseTo(0.5)
    expect(changeFraction(50, 100)).toBeCloseTo(-0.5)
  })
})
