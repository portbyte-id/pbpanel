import { describe, expect, it } from "vitest"

import { formatBytes, joinLines, splitLines } from "@/lib/sitecache"

describe("splitLines", () => {
  it("drops blank lines and trims each entry", () => {
    expect(splitLines("  /a \n\n/b\r\n  \n/c")).toEqual(["/a", "/b", "/c"])
  })

  it("joins entries back one per line", () => {
    expect(joinLines(["session_", "wp-"])).toBe("session_\nwp-")
  })
})

describe("formatBytes", () => {
  it("scales to the largest unit that keeps the figure under 1024", () => {
    expect(formatBytes(512)).toBe("512 B")
    expect(formatBytes(2048)).toBe("2.0 KB")
    expect(formatBytes(3 * 1024 * 1024)).toBe("3.0 MB")
    expect(formatBytes(120 * 1024 * 1024)).toBe("120 MB")
  })
})
