import { describe, expect, it } from "vitest"

import { baseName, formatBytes, mountUsePct, percentOf } from "@/lib/disk"

describe("formatBytes", () => {
  it("picks the nearest unit", () => {
    expect(formatBytes(0)).toBe("0 B")
    expect(formatBytes(512)).toBe("512 B")
    expect(formatBytes(2048)).toBe("2 KB")
    expect(formatBytes(3 * 1024 ** 2)).toBe("3.0 MB")
    expect(formatBytes(1.5 * 1024 ** 3)).toBe("1.5 GB")
    expect(formatBytes(2 * 1024 ** 4)).toBe("2.00 TB")
  })

  it("treats negative and non-finite input as zero", () => {
    expect(formatBytes(-5)).toBe("0 B")
    expect(formatBytes(Number.NaN)).toBe("0 B")
  })
})

describe("percentOf", () => {
  it("rounds the share of a whole", () => {
    expect(percentOf(1, 3)).toBe(33)
    expect(percentOf(2, 3)).toBe(67)
  })

  it("is zero when there is no whole", () => {
    expect(percentOf(5, 0)).toBe(0)
  })
})

describe("mountUsePct", () => {
  it("is the used share of the total", () => {
    expect(mountUsePct({ path: "/", device: "", type: "ext4", total: 200, used: 50, free: 150 })).toBe(25)
  })
})

describe("baseName", () => {
  it("returns the last path element", () => {
    expect(baseName("/www/services/sites/example.test")).toBe("example.test")
    expect(baseName("/")).toBe("/")
    expect(baseName("relative")).toBe("relative")
  })
})
