import { describe, expect, it } from "vitest"

import { joinOrigins, newRedirect, REDIRECT_CODES, splitOrigins } from "@/lib/sitehttp"
import { siteSectionList } from "@/pages/SiteDetailPage"

describe("site redirect helpers", () => {
  it("starts a new rule as an exact 301 that keeps the query", () => {
    expect(newRedirect()).toEqual({ kind: "exact", source: "", target: "", code: 301, keep_query: true, note: "" })
  })

  it("offers only the four status codes nginx renders", () => {
    expect([...REDIRECT_CODES]).toEqual([301, 302, 307, 308])
  })

  it("reads origins one per line and drops blank lines", () => {
    expect(splitOrigins(" https://a.example \n\n https://b.example\n")).toEqual(["https://a.example", "https://b.example"])
    expect(joinOrigins(["https://a.example", "https://b.example"])).toBe("https://a.example\nhttps://b.example")
  })

  it("lists the redirect and header sections in the site menu", () => {
    const ids = siteSectionList(false).map((s) => s.id)
    expect(ids).toContain("redirects")
    expect(ids).toContain("headers")
  })
})
